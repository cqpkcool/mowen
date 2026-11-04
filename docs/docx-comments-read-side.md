# docx 批注的读侧（`word/comments.xml` + 三枚锚点 → 底色与气泡）

日期：2026-11-04。批次 #45。未提交。

改动面：新增 `internal/wordproc/impl/docx_comments.go`（448 行，读者）、`impl/docx_comments_html.go`（207 行，出口）、
`impl/docx_comments_test.go`（行为用例）、`impl/docx_comments_fence_test.go`（8 条结构围栏）；
读数侧接线在 `impl/docx_measure.go`（`:108` 警告、`:379` 底色清单、`:396` 气泡归属），
发射在 `impl/docx_html.go`（`:604` 高亮、`:617` 气泡）；
形状位长在读数模型上（`spi.CharLayout.Cmt`、`spi.ParaLayout.CmtOpens`）；
前端动两片：`split/app.js/08e-doc-layout.js` 的 `layoutDocComments`（`:385`，调用点 `:355`）与
`split/app.js/08g-doc-nav.js` 的两处豁免（`:215`、`:536`）；
e2e 夹具在 `e2e/lib/make_docx.js`（`commentsXml` `:112`、`commentsExXml` `:134`、段上的三枚锚点 `:217-219`、
Content_Types 与关系表 `:239` `:294-310`）与 `e2e/lib/office_fixtures.js`（`CMT_NAME`/`CMT_THREADS`/`CMT_PARAS`/
`CMT_BUBBLES`/`CMT_ROOTS_PER_PARAS`），判据在 `e2e/verify_office_view.js` 的 Z 组十四格。
写侧（`spi.ParaPatch`／`CharPatch`／`styleedit`／`doc-format` 字段表）**零改动**，理由见 §10。

## 1. 这一批解决的是哪一个坏法

Word 里的批注是两件事叠在一张纸上：被批注的那几句话有**底色**，纸面右侧挂**一枚气泡**（作者、日期、正文、回复）。
改之前我们的读侧完全没有这一路，坏法是一件：批注的文字在预览里一个字都看不见——
Word 打开同一份文件看得见右侧那一栏，我们只画正文，读者以为这份文档没被人写过意见。

这一族是**参考项目有实证**的（A 档，具名读函数，不是照抄界面）：

- `crates/doc-core/src/session.rs:3249-3254`——模块注释写明这一族是两个 C-ABI 接口的薄封装，
  并给出分工：`get_comment_threads_json` 返回全文档批注文本，`take_comment_hits_json` 返回
  「最近一次 `render_writer_viewport` 调用中可见」的批注坐标，**两者用 comment_id 关联，调用方（Slint 端）自行拼装展示**；
- `crates/doc-core/src/session.rs:3260` `pub fn get_comment_threads_json`、`:3274` `pub fn take_comment_hits_json`；
- 壳侧的消费者两处：`crates/slint-shell/src/main.rs:903-940`（文档打开时填一次 `comment_threads`）与
  `:2533-2699`（每次视口渲染后拼 `CommentBubble` 数组、做纵向避让、`set_writer_comment_bubbles`）。

所以本批照那个分法做两层：**串**（作者/日期/正文/回复/已解决）住在 `commentStore`，
**盖住了哪几串**（区间）也在 Go 现算；而「这一枚落在纸面第几行」交给前端——
参考侧那两枚 `line_top_pt`/`line_bottom_pt` 出自盘外内核（`roe-api`，那棵树不在盘上），
我们没有内核，行位置只有浏览器量得出（与行网格、翻页、制表位同一族既有裁定）。
Go 因此只发不依赖字体的那份事实：左右位置、宽度、内容、配色档、锚点归属（`data-anchor`）。

## 2. 判据的出处（六条口径，各钉一次）

规范条款：ECMA-376 Part 1 §17.13.5（`w:commentRangeStart`／`w:commentRangeEnd`／`w:commentReference` 三枚元素）
与 §17.13.5.3 `w:comment`；`w15:commentsExtended` 那一族是 MS-OI295A 的扩展，关联键是 `w14:paraId`。

① **区间按字节偏移比，不按「第几个 run」比**。三枚锚点里前两枚直接住在 `w:p` 名下（可以落在一段的最前或最后，
   不在任何 `w:r` 里），第三枚住在一枚自己的 run 里。按 run 序号比就会把「开在段首」那种写法数错。
   这一条与 `tabMarksIn` 同一口径。
② **「谁是回复」的关联键是 `w14:paraId`，不是 `w:id`**。实测本机 `comments.docx`：
   回复那条写 `<w15:commentEx w15:paraId="51973FE8" w15:paraIdParent="2596C45C" w15:done="0"/>`，
   而 `2596C45C` 正是 `w:id="3"` 那串**第一个** `w:p` 的 paraId（`51973FE8` 是 `w:id="4"` 首段的 paraId）。
   按 `w:id` 去配就永远配不上，画面上只是「回复不见了」。
③ **配色档来自文件里顶层串的出现次序取模，不许按作者名 hash**。参考侧那一枚 `color_idx` 出自盘外内核，
   且明令壳侧不许重算 hash（`main.rs:2603-2605`：「直接复用，不在 Slint 端重新计算 hash，保证与 roe 侧高亮色一一对应」）。
   盘外那一枚数我们拿不到，能钉住的是它的**语义**：一个出处、按串序、高亮与气泡同色。
   按作者名取档会把同一作者的两串相邻批注撞成同一档（本机 `comments.docx` 五枚 author 全是 `Jesse Rosenthal`，
   按作者分档就是五枚同色——这一条被真机差分当场抓住过）。具体色值取 Word 批注默认色板的同族色，不是从它那里抄的数。
④ **头像缩写按参考侧规则现算，不用文件里的 `w:initials`**。规则逐字抄 `main.rs:2624-2637`
   （那边自注是抄 `roe-writer/src/tile.rs` 的 `reply_avatar_label`）：首字符是 ASCII 字母→按空白分词取每词首字母、
   大写、最多两枚；首字符不是 ASCII 字母（中文姓名正是这一条的目标）→就取那一个字符；空作者→空串。
   实测同一份 `comments.docx` 里五枚 `w:initials` 全写着 `jkr`（作者手工缩写的），按规则画出来是 `JR`。
   两处各画一套就是「预览与参考不一致而没人报错」。
⑤ **一枚 run 被几串盖住就描几层的「清单」，但只描一层的「色」**。CSS 的 `background-color` 只有一层，
   叠两枚色就是替文件编一个它没写的合成色。所以底色取清单里第一枚的档，完整清单写在 `data-cid` 上
   （空格分隔的 root id）。真机就有重叠：`comments.docx` 的锚点次序是
   `start 3`→`start 4`→`end 3`→`ref 3`→`end 4`→`ref 4`。
⑥ **「画不出来」与「这份文件本来就没批注」在页面上是同一张脸**，所以三处缺口必须进文档级警告（§8），
   且警告只有一个出口。

## 3. 实测：盘上带批注部件的每一份文件

表由 `python scratch/cmtdoc/probe_corpus.py` 现产出（原始行全在 `scratch/cmtdoc/corpus_out.txt`）。
那份探针用 ElementTree 独立解 `w:comment` / `w15:commentEx` / 三枚锚点，与本仓 Go 一行代码不共用——
**文档里的数不许手改，改了就先跑探针。**

遍历 `D:/dev/gencode/workspace/agent` 下 210 份 `.docx`，**48 份**带 `word/comments.xml`，其中 **43 份是空部件**
（一条 `w:comment` 都没有——pandoc 的 golden 文件全这一形）。非空的那五份：

| 文件（相对 `grok/agent/doc/pandoc/test/docx/`） | 串数 | 顶层（摘掉回复后） | `commentsExtended` | `done=1` | 回复 | 多段串 | id 起点 | `w:date` | `w:initials` | 锚点（开/收/引） |
|---|---|---|---|---|---|---|---|---|---|---|
| `comments.docx` | 5 | 4 | 在 | 0 | 4→3 | id 2（三段） | 0 | 四枚带 Z 的串 | 五枚全 `jkr` | 5/5/5 |
| `comments_warning.docx` | 1 | 1 | 在 | 0 | — | id 1（两段） | 1 | 一枚带 Z | `jkr` | 1/1/1 |
| `golden/comments.docx` | 5 | **5** | **无** | 0 | — | — | 0 | 同上四枚 | **全空串** | 5/5/5 |
| `golden/track_changes_scrubbed_metadata.docx` | 1 | 1 | 无 | 0 | — | — | **3** | **空串** | 空串 | 1/1/1 |
| `track_changes_scrubbed_metadata.docx` | 1 | 1 | 无 | 0 | — | — | **3** | **空串** | `A` | 1/1/1 |

逐条形状与它的用处：

- **`comments.docx`**：五枚 `w:comment` 的 id 是 `0 1 2 3 4`，`commentsExtended.xml` 里五条 `commentEx`
  的 `done` 全是 `0`。其中一枚的键是 `475FE386`——那是 `w:id="2"` 的**第三段**的 paraId，
  对不上任何一串的首段。真文件才有这种悬空键，夹具里没有。它同时是给「只认第一段」那条规则（§2②）的钉子：
  如果改成认最后一段，这份文件上恰好因为「五条 `done` 全为 0」而看不出差别——台账 C17 那格如实记为存活。
- **`golden/comments.docx`**：同一批串的另一种导出，**没有扩展部件**。于是回复关系在文件里根本不存在，
  `w:id="4"` 自成一串、自成一枚气泡（顶层 5 枚）。这正是「部件缺席就不叠」那条分支的真机形状
  （Word 2016 以前的文件、以及一部分 WPS 产物都是这一形）。它也是台账 C18 那格的靶子。
- **两份 `track_changes_scrubbed_metadata.docx`**：`w:id` 从 **3** 起、`w:date` 是**空串**、`w:initials` 一枚被洗掉。
  这两条把两个假设打掉：「id 是 0 起的小整数」与「日期总能格式化」。所以 `colorOf` 用串序而不是把 id 当数，
  `cmtDateText` 对形状不对的串一律**原样回**（空串就画成「没有日期」，不许补一个今天的）。
- **43 份空部件**：这是「部件在包里但一条批注都没有」的形状，与「包里没有部件」在画面上相同，
  而**都必须静默**——为它报一句警告就是替文件编内容。差分账里 `golden/notes.docx` 那一行钉的就是它。

差分账两条（都在 `impl/docx_comments_test.go` 末尾）：
`TestCommentsRealCorpus` 把 `comments.docx` 里被批注的那五枚 run 的**归属**逐枚对上独立解出的 root id
（`some text to have a comment `→0、`a new paragraph.`→1、`And so`→1、`more`→2、`comment in a comment`→3，
且任何一枚都不许带回复的原 id 4）；`TestCommentsRealCorpusShapes` 把上表五份加一份空部件的
**气泡枚数 / 有没有报警 / 「已解决」有没有显形**逐份点名。两条都带夹具退化守卫（真机文件不在盘上时 `t.Logf` 明跳，不静默）。

## 4. 读侧的形状（函数 ↔ 行 ↔ 拦的是什么）

`docx_comments.go`（读者）：

| 函数／类型 | 行 | 拦／给什么 |
|---|---|---|
| `relTailComments`／`relTailCommentsExt` | `:34` `:35` | 关系类型按**最后一段路径**的尾巴比（命名空间年份段会变，末段不会）；两枚尾巴互不为后缀，所以两趟查找各只命中自己那条 |
| `commentsPartWord`／`commentsExPartWord` | `:37` `:38` | 关系表缺席时的缺省路径（Word 自己写死的那两个名字） |
| `commentThread` | `:46` | id/author/initials/date/done/paras/paraID/replies；多带 `Initials` 是因为文件里真写着它，但画气泡用的不是它（§2④） |
| `commentRange` | `:65` | `From`/`To`/`Open`/`HasEnd` 四枚：`To` 在缺收尾时退到引用符，`HasEnd` 单独记一笔进缺口 |
| `commentStore` | `:79` | `byID`/`order`（只含 root）/`root`（任意 id→root id）/`ranges`（按 From 升序）/`pos`（顶层下标，配色与画序共用一份）＋三处缺口 |
| `partNameByRelTail` | `:103` | 与 `numberingPartName` **同形而不共用**：那一条是批次 43 台账钉住的共用出口，改它要重跑那本 23 格；真出现第三家再合 |
| `comments()` | `:122` | 惰性：一次预览里正文与页眉页脚各读一趟，同一枚部件只解一遍 |
| `readComments` | `:136` | 装配次序定死：`loadThreads`→`linkThreads`→`scanAnchors`→`indexRoots`（下标必须在摘掉回复之后编，见围栏） |
| `loadThreads` | `:159` | 每枚 `w:comment` 一条串，正文逐段；文字走该 part 自己的 `ooxml.RunsInSpan`（与正文同一把尺子）；同 id 定义两遍按先出现那条算 |
| `linkThreads` | `:208` | 两轮：先落 `done`、再挂回复（要父串已认全）；多层链在这一圈拍平到根；末尾把非 root 从顶层清单摘掉 |
| `truthy15` | `:276` | 认 `w15:done` 的 `"1"/"true"`；`"0"/"false"`/没写＝未解决 |
| `scanAnchors` | `:286` | 三枚锚点配成区间，三种退化各有说法（§5） |
| `covering` | `:346` | 某枚 run 的起点被哪几串盖住→回 **root id** 清单，按 root 去重（不是按相邻去重） |
| `opensIn` | `:378` | 该段区间里开了哪几串→气泡挂在这段之后；与 `covering` 同一口径，两处各数一遍就是两把尺子 |
| `thread` | `:400` | 按 root id 取串；取不到回 nil，界面据此画「引到了但没内容」（不画气泡） |
| `avatarInitials`／`isASCIILetter`／`upperASCII` | `:415` `:438` `:443` | §2④ 那三条分支，逐字对齐参考侧（`is_ascii_alphabetic` 不是 `alphanumeric`，数字打头走「取该字符本身」） |

`docx_comments_html.go`（出口）：

| 名字 | 行 | 拦／给什么 |
|---|---|---|
| `cmtGapRightPt`／`cmtWidthPt` | `:29` `:30` | 两枚数只许住在这一处：`8.0`←`main.rs:2642 rx=doc_w+8.0`，`260.0`←`main.rs:2647 rw=260.0` |
| `cmtColor`／`cmtPalette` | `:35` `:46` | 八档，`Line`（气泡左边线＋头像底）与 `Tint`（正文底色）成对，改档数＝替整本文件重新上色 |
| `colorOf` | `:61` | `st.pos[id] % len(cmtPalette)`；回复沿用父串那一档 |
| `indexRoots` | `:73` | 给顶层清单逐串编号（配色与画序共用这一份下标） |
| `cmtHighlightHTML` | `:85` | `<span class="wp-cmt" data-cid="…" style="background-color:#Tint">`；清单全写、色只取第一枚 |
| `cmtBubbleHTML` | `:99` | 气泡整块：`position:absolute;left:100%;margin-left:8pt;top:0;width:260pt;border-left:3pt solid #Line`＋头像/作者/已解决/日期＋逐段正文＋逐条回复 |
| `cmtTextHTML` | `:150` | 空白段补 `&#160;` 占位（作者敲的那次回车不许在画面上消失） |
| `cmtParasFor` | `:159` | 一条段都没有时给一个空串——引到了就该看得见「这里有一条批注，只是没有内容」 |
| `cmtDateText` | `:173` | 最小整理：`T`→空格、截到分、带 `Z` 明写 `UTC`；**不换算时区**（那是替文件编一个它没写的偏移），形状不对一律原样回 |
| `cmtWarnTexts` | `:188` | 三句缺口话的唯一出口（§8） |

接线两处（读数→发射）：`docx_measure.go:379` 给每枚 run 挂 `Cmt`、`:396` 给每段挂 `CmtOpens`、
`:108` 打印警告；`docx_html.go:604` 描底色（在 `runHTML` 之后包一层）、`:617` 挂气泡（在段末、编号标记之后）。

## 5. 区间的三种退化与层级

`scanAnchors` 逐枚认三件事：同一枚 id 开两次按第一次算（与 `byID` 的去重同口径）；
`commentRangeEnd` 只认第一次出现的那枚。配出来的区间有三种形状，各有一句说法：

1. **开与收都在**：区间 `[Start, End)`，底色照描。
2. **只写了开锚点**（Word 允许这种省略写法，它仍是有效批注）：退到那枚 `w:commentReference` 的偏移为止。
   不许收成零宽——那样高亮整段消失；也不许一路描到段尾——那才是替文件编内容。
   Word 在这种情况下描的是「从这里到段尾」，两处宽度会差一点，所以这一形**必须报**（§8 第三句）。
3. **连引用符都没有（或它在开锚点之前）**：区间收成零宽，只画锚点、不画高亮，同样报那一句。

另有一形不在区间里而在部件上：**批注部件在包里但结构读不出**（§8 第一句）。
它不能让整份读侧崩——正文的底色仍来自锚点，与串无关，所以坏掉的只有气泡那一路。
`MissingRefs`（正文引了、部件里没那条）走的是另一句：位置照描底色（锚点是文件里真写了的），
但**不画空气泡**——画一枚空气泡比不画更骗人。

层级由 `root` 那张映射表定：`st.root[id] = id` 在 `loadThreads` 里给每一串自指，
`linkThreads` 里把回复改成父串的 id（多层链先走到最顶）。参考侧同一条也叫这个名字
（`main.rs:2583-2597`：「回复与父批注同锚点，命中里会出现回复 id；映射回根 id 并按根去重」）。
`covering` 与 `opensIn` 都回 root id，且**按 root 去重**——不是「只去相邻重复」：
区间按起点排，root 1 夹着 root 2 时次序是 1、2、1，相邻判据放过最后一枚，
`data-cid` 上就写着「1 2 1」，前端拿它做映射会数出两枚同串。

## 6. 出口：纸面上的那一格

```
<span class="wp-cmt" data-cid="1 2" style="background-color:#F3E8FA">…被批注的正文…</span>
<span class="wp-cmt-box" data-cid="1" data-anchor="p:0"
      style="position:absolute;left:100%;margin-left:8pt;top:0;width:260pt;display:block;…
             border-left:3pt solid #8E44AD;background:#FFFFFF;…">
  <span class="wp-cmt-head">…头像 JR / 作者 / 已解决 / 2016-05-09 16:13 UTC…</span>
  <span class="wp-cmt-body">…一段一行…</span>
  <span class="wp-cmt-reply" data-cid="4">…作者+日期+正文…</span>
</span>
```

三条形状裁定：

- **气泡只用 `<span>`**：宿主是 `<p>`，HTML5 解析器一见 `<div>`/`<p>` 就把 `<p>` 关掉——
  那样气泡掉到段落外面、翻页时不再跟着正文走，而错位在纸面上只是「气泡偏了一点」，没有任何一条报错会来拦。
- **`left:100%` ＋ `margin-left:8pt`**：`left:100%` 对的是纸面（`.wp-sec` 有 `position:relative`）的右缘，
  再让开 8pt——与参考侧 `rx = doc_w + 8.0` 同一枚数。`top:0` 是占位，实际值由前端写（§7）。
- **高度不抄参考侧的 110pt**：`main.rs:2648` 那个 `rh: 110.0` 是 Slint 量不了内容时的写死值，
  那边注释自己承认「估算高度，不追求与 Slint 端一致」（`main.rs:2658-2663` 那一整段 `estimate_text_lines`）。
  我们的气泡长高由页面里的文字自己撑——写死就会把长批注截断，那是看得见的丢内容。

样式全写在 inline：这一族不许往全局 CSS 写 `.wp-` 选择子（与版式那棵树同一裁定，见 `20-doc-layout.css` 顶部），
写了就有第二个出处，同一份文档在预览与导出里会因全局样式改动而分叉。类名 `wp-cmt`／`wp-cmt-box`
是跨语言契约：Go 发射、前端 08e 按它排纵向、08g 按它拦进大纲与查找/字数。

## 7. 前端那一趟：`layoutDocComments`（08e）

参考项目也是这一分工——内核给「哪一行」，壳负责排气泡与避让（`main.rs:2582-2693`）。
我们的「哪一行」只有浏览器量得出，所以 08e 在纸面上现量：

- **次序排在翻页之后、缩放还原之前**（`:355` 那一行）：与角标那两条同一次序的理由——
  ① 克隆出来的第二页第三页也要有气泡，而它们在这趟循环里还不存在；
  ② 翻页把整段连同它名下的气泡一起搬进新纸，翻之前量的 `offsetTop` 到落定那一刻全错位。
- **两枚几何数都不写死，从后端发的那一枚元素上抄回来**：间距取气泡自己的 `margin-left`
  （后端按参考侧的 8pt 发出），右侧留白取 `box.offsetWidth`（那是后端发的 260pt 量出来的像素）。
  在 JS 里再写一遍 8 或 260 就是第二把尺子——后端改了数而这里没跟着改时，页面上只是「气泡离纸面远了一点」，
  没有任何一条判据会红。
- **逐页各起一个游标**：`top = max(段自己的 offsetTop, 上一枚的下沿 + gap)`（`:406`）。
  最后一行越过纸底是允许的（它落在纸与纸之间的桌面上，不压任何正文）；
  为了不越纸底去回压上面的气泡，就会把三条挤成一叠——那更糟。
- **留白随批注走**：`doc.style.paddingRight` 按最需要的那一枚气泡让出的宽度写；
  同一块纸面先看带批注的文件、再看没批注的那一份时必须**收回 0**（`:391`），
  否则一份没有批注的文档会白让出半栏空白。

两处豁免在 08g：`wp-cmt-box` 不进大纲那一栏的文字（`:215`）、也不进查找与字数共用的那把行尺子（`:536`）。
被批注的正文那层 `wp-cmt` **不在**豁免里——那些字是文档正文，只是描了底色；剔掉就真成了「数据没显示」。

## 8. 警告：三句话，一个出口

`cmtWarnTexts`（`docx_comments_html.go:188`）是三句话的唯一出处，由 `docx_measure.go:108` 在 `measureWithDoc` 里打印一次：

1. `%s 在包里但结构读不出`——部件坏了（点名部件名，且一份文档只报一次：`measureParas` 被正文、页眉、页脚、
   模板页型各走一遍，挂在那里同一句话会出现四遍，而这些话要进模型上下文）；
2. `正文引了批注 %s，但批注部件里没有那几条`——引到了却解不出串，这些位置不画气泡；
3. `批注 %s 写了 w:commentRangeStart 却没写 w:commentRangeEnd`——并说明与 Word 的画法差在哪。

预览那一路（`docx_html.go`）**不**再开第二处：它靠 `lay.Warnings` 继承。围栏按调用点与 append 条数两头钉
（一处、三句，多一条就是噪声）。

## 9. 与参考侧的三处刻意差别（如实记账）

1. **避让的间距**：参考侧 `BUBBLE_GAP_PT = 8.0`（`main.rs:2684`）是气泡之间的**最小垂直间距**，
   与它离纸面右缘的 8pt（`:2642`）是两枚独立的数。我们把气泡自己的 `margin-left` 复用成纵向步长——
   因为后端只发一枚 8pt，前端要读回来就不许有第二把尺子。差别是量级上的（10.67px 的间距 vs 8pt＝10.67px 的间距，
   同一个数两种用途），不是缺了什么。参考侧另外还要 `estimate_text_lines` 估高（`:2664-2673`），
   我们量得到真实 `offsetHeight`，所以那一整段不需要移植。
2. **锚点的粒度**：参考侧的高亮锚是「行」，且 v162 把连接线起点对齐**行底**（`main.rs:2599-2602`：
   此前对行顶是纵向错位的根因之一）。我们的最小单位是**段**（`data-anchor="p:N"`），行位置由前端在那一段里现量。
3. **`color_idx` 的来处**：参考侧那一枚数出自盘外内核，壳侧不许重算。我们退到它的语义（§2③），
   色值本身取 Word 默认批注色板的同族色，不是从它那里抄的——这条不是「实现对不上」，是那枚数本来就不在盘上。

## 10. 刻意不进写侧（本批唯一的界线）

`spi.ParaPatch`／`CharPatch` 里没有批注那一位，`styleedit` 整目录零 `commentRange`/`w:comment`/`comments.xml`，
`doc-format` 的字段表没有批注键，前端也没有「新建批注」或「解决」那两枚钮。加进去就是假旋钮：
本批只解出「文件写了什么」，还没做「怎么把它写回去」——真接写侧要同批改 `styleedit` 的锚点写入、
`comments.xml`／`commentsExtended.xml` 两个部件的写入、字段表与那一排钮，那是契约面，等裁定。
这条界线与批次 42 的底纹、批次 43 的编号是同一条理由，由围栏钉住（§11）——
读数侧那两位（`CharLayout.Cmt`、`ParaLayout.CmtOpens`）必须在，否则「写侧没有」这句判据就成了空话。

## 11. 五面尺子的分工

（这一节的每一枚数都从当轮产物现抄：台账由 `scratch/cmtmut/gen_ledger.py` 从 `run_all.py` 的 CELLS 与运行日志生成，
不手抄。）

| 尺子 | 位置 | 钉什么 | 账面 |
|---|---|---|---|
| 行为单测 | `impl/docx_comments_test.go` | 部件按关系找／缺省名回退、三枚锚点配区间与三种退化、`paraId` 关联键、回复归回根串且去重、多层链拍平、逐段正文与空段占位、配色按串序且高亮与气泡同档、`data-cid` 的清单形状、缩写三枚分支、日期的两种带法与「不发明偏移」、三句缺口话各点名、注入串转义 | 24 条，全 PASS（整包基线 **188 PASS / 0 FAIL**，`go test ./internal/wordproc/impl/ -count=1 -v`） |
| 结构围栏 | `impl/docx_comments_fence_test.go` | 写侧模型没有批注那一位（同一条测读数侧必须有 `Cmt` 与 `CmtOpens`）＋`styleedit` 整目录零锚点、警告一处出口且三句各一条、高亮与气泡各一处发射点、气泡两枚数只住常量且前端必须读回来、配色不按 hash 且 `indexRoots` 排在 `linkThreads` 之后、两枚关系尾巴与两枚缺省路径的封闭性、`covering`/`opensIn` 同口径去重、前端次序与两处豁免跨语言同串且 `.wp-cmt` 不进任何一片 CSS | 8 条，全 PASS |
| 变异台账 | `scratch/cmtmut/run_all.py`（Go 产品码＋两片 JS 同源，因为围栏现读分片源码） | 每格改一处、跑整包、按 sha256 还原——「这一格的判据真会红」的自证 | **51 格＝47 抓＋4 如实存活**（H10 等价体、H16 结构不可达、C16／C17 夹具缺口），COMPILE 0、靶子没红 0；当轮日志 `scratch/cmtmut/sweep5.log`，账面由 `gen_ledger.py` 现生成（`scratch/cmtmut/LEDGER.md`） |
| 真机差分 | `TestCommentsRealCorpus`＋`TestCommentsRealCorpusShapes`，期望值出自 `scratch/cmtdoc/probe_corpus.py` | 上表那五份真文件与 43 份空部件里的每一种形状 | 2 条，全 PASS || 真浏览器 e2e | `e2e/verify_office_view.js` 的 Z 组十四格（夹具 `office_comments.docx`：五段正文、三枚气泡、一段两枚重叠区间、一条悬空引用、一条 `done=1`、一条回复、一条两段正文） | 屏幕上的形状：Z2 每一枚气泡坐在这张纸右缘之外且让开的数回来就是它自己的 `margin-left`、Z3 同页相邻两枚不重叠也没有一枚浮在自己那段之上、Z4/Z5 逐段气泡与底色清单与夹具那份逐段同判、Z6/Z7 字数不吃气泡里的字而描了底色的正文照旧命中、Z8「已解决」只在 `done=1` 那一枚、Z9 回复折进父串不再多画一枚、Z10 作者/缩写/日期逐字来自文件且没被换算成本机时区、Z11 两段正文逐段各占一行、Z12 悬空引用在提示条上有交代且纸上没有空气泡、Z13 右侧留白随批注走（换回没批注那份就归位）、Z14 三枚气泡线色两两不同且不是 0 宽 | 14 格全 PASS，整本 `RESULT: PASS=160 FAIL=0`（`bash e2e/run_office_view.sh`） |

三件必须记下来的记账经过（它们比账面数字更有用）：

- **两片前端分片为什么进这本 Go 台账**：`docx_comments_fence_test.go` 用 `os.ReadFile` **现读分片源码**，
  所以 08e/08g 的坏法（选择子拼错、避让那一句被删、把 8 或 260 在 JS 里再写一遍）在 `go test` 里就红，
  不需要浏览器、也不需要为每格重构建一份 exe。反过来 e2e 跑的是出厂二进制，**吃不了变异**——
  所以凡「只有 e2e 抓得到」的形状都如实落在第二节（存活）或改造成静态腿。这一族因此只有一本台账。
- **四条 ALIVE 曾被误记，各补了一条判据才翻红**（第一轮扫描 38 抓／6 存活，其中四条不是坏法而是资产缺口）：
  C02 与 C12（气泡来自 `ranges` 而非顶层清单，那份配色夹具又不带扩展部件 ⇒ 顶层清单的完整性没人问过）
  补 `TestCommentsColorOrderIgnoresReplies`；H09（`data-cid` 的分隔符只住在发射出的属性里，
  切片侧用例自己 `Join(",")` 比 ⇒ 改分隔符全绿）补 `TestCommentsHighlightCarriesBothRoots`；
  L06（围栏那趟数了选择子与次序，唯独没数「上一枚的下沿」那一句）补一条静态腿。
  三处补完复跑，四格全部 KILLED。
- **新补的真机形状用例配了自己独有的格子**：`TestCommentsRealCorpusShapes` 起初没有任何一格指向它
  （C18 被 `TestCommentsColorOrderIgnoresReplies` 先抓，台账按日志把 C18 的靶子改成那条并写明「两条判据各钉一层」）。
  补 **C19**——在 `readComments` 里把「空部件」也当成「坏部件」（`st.loadThreads(nd)` 之后多写一句 `st.Unreadable = name`）——
  才自证：合成夹具走的是「包里根本没部件」那条分支，**只有真机差分那一条会红**。
  口径：一条新判据如果在这本台账里找不到自己独有的格子，它就只是「多一条会跑的断言」，不是尺子。

## 12. 已知未修（等裁定）

1. **批注的写侧**（§10）：新建批注、写回锚点、`done` 标志与「解决」那一枚钮，全族未做。
2. **敌意作者名那一条到不了发射点**：台账 H16 那格（把 `wml.EscapeAttr(th.Author)` 改成裸串）在 Go 侧存活。
   根因不是判据松：`wml` 没有属性实体解码（只有写侧的 `escapeAttr`），一枚原始 `"` 会当场终止属性，
   夹具里的 `Author` 回读就是空串——要量这一族得先动 `wml` 底座（那是另一条契约面）。
   正文那一路的转义由 H17 钉着（它是可达的）。
3. **多层回复链（回复的回复）没有夹具**：台账 C16 那格存活——两份夹具都只有一层链，
   拍平到根那一圈从来没被走到。真机盘上也没有多层样本（§3 的 48 份里 `reply_of` 只有 `4->3` 一条）。
4. **多段正文的批注挂扩展部件**：台账 C17 那格存活——认首段与认末段两种取法在现有夹具与真机上
   恰好不可分（`comments.docx` 五条 `done` 全为 0，那条多段串又没有 `paraIdParent`）。
   规则本身按 Word 的实际写法钉死在 `loadThreads` 的注释里，但没有一条判据能证明它没被改回去。
5. **`data-cid` 目前没有 JS 读者**：它是出站契约（给页面、模型与 e2e 的三枚事实），
   谁哪天按它做「点击气泡高亮对应正文」，那一条分隔符契约就会变成活的契约——
   现在由 `TestCommentsHighlightCarriesBothRoots` 与 H09 那格钉形状。
