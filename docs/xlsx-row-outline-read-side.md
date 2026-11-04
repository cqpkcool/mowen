# 办公窗 xlsx 行分组（分级显示）读侧与那一枚折叠钮

本文是实现文档（不是规格）：记录 `internal/sheetproc/outline.go` + `model.go` + `html.go`
→ `split/app.js/15c-office-xlsx.js` + `style.css/24-doc-grid.css` 这一条链**当下真正长什么样**、
每条判据住在哪个文件、账面数字怎么现量。读侧总口径在 `docs/excel-preview-sheetproc.md`
（该文件此刻在 git 里显示为未提交删除，见项目记忆「docs/ 工作树被清空」），样式写侧在
`docs/xlsx-cell-style-write-side.md`。

参考项目对照：`D:\dev\gencode\workspace\agent\grok\agent\doc\roe-desktop`（Rust/Slint）。
这一族的证据是 A 档（盘上有自己算的读函数，不是只有一条 FFI 包装）：

| 出处 | 内容 |
| --- | --- |
| `crates/slint-shell/src/calc_outline.rs` | `scan_group_rows` 纯函数（文件头写明零 use、零 FFI） |
| `crates/slint-shell/src/main.rs:1905` | 汇总行命中判据 `match (cur_level, next_level) { (Some(c), Some(n)) if c < n …` |
| `crates/slint-shell/src/main.rs:1869-1876` | 钮的几何：`btn_margin = 1.0`、`bx_local = cw_px - btn_size - btn_margin` |
| `crates/slint-shell/src/main.rs:1934-1937` | 扫描上界取 used range 行数 - 1 |
| `crates/slint-shell/src/main.rs:1949-1952` | `summary_below` 写死 `false` + TODO「内核未解析该属性，待 roe 暴露 get_summary_below」 |
| `crates/slint-shell/src/main.rs:1893-1952` | `CollapseTracker`：`hidden_rows` 与 `collapsed_groups` 两本账 |

我们比参考多做了一件事、少做了一件事：多做的是**方向读文件**（`outlinePr@summaryBelow`，
§3），少做的是 **.xls 的行分组层级**（§8，页面上有那句话点名）。

---

## 1. 一条读链，四步

```
xl/worksheets/sheetN.xml 的 <row outlineLevel=… hidden=…> + <sheetPr><outlinePr summaryBelow=…>
        │  excelize v2.11
        ▼
loadSheet(model.go:158-191)   每行现问层级 → setLevel / outlineRows++ / hiddenRowNums[rn]
        ▼
collapsePlan(outline.go:115)  groupTrigger 判汇总行 + scanGroupRows 算区间 → []collapseGroup
        ▼
sheetHTML(html.go:153-200)    <th … data-ol-level="L"> + <span class="ws-ol-btn" …>
        ▼
15c officeOutlineToggle       只改纸面：tr[hidden] + data-ol-by 归属，一枚补丁都不发
```

`collapseGroup{SumRow, Start, End}` 与区间都是 **1-based**（Excel 的行号）；
`scanGroupRows` 与 `groupTrigger` 收的是参考那一套 **0-based**，接缝只在
`outline.go:133` 那一行（`Start: s0 + 1, End: e0 + 1`）。台账里 G3 那一格钉的就是它。

## 2. 层级为什么不能问迭代器

`model.go:166` 用的是 `f.GetRowOutlineLevel(name, rn)`，不是 `it.GetRowOpts().OutlineLevel`。
后者**存在但永远是 0**：excelize v2.11 的 `extractRowOpts`（`rows.go:206-217`）只往里填
`StyleID / Hidden / Height` 三样，`OutlineLevel` 一枚都没赋过。照着它读，整张表"没分组"
而且不报错——这正是批次 49 点名的「被中间层挡住」那一类，本批次是现场证据。
台账 G6 那一格把它改回 `GetRowOpts()`，由 `TestLoadSheetReadsSparseOutline` 与
`TestLoadSheetReadsLevelsOfHiddenRowsToo` 抓住。

层级要在「隐藏行 `continue`」**之前**取（`model.go:158-171`）：Excel 折叠一组的表达就是
`outlineLevel>0` 加 `hidden="1"` 这一对，先 continue 就永远读不到被折住的那些级。G7 那一格
把 `setLevel` 包进 `if !Hidden`，两条判据同时红。

## 3. 方向：`outlinePr@summaryBelow`，而不是写死

`scanGroupRows`（`outline.go:22-49`）逐字照参考的 `calc_outline.rs`，`groupTrigger`
（`outline.go:62-67`）的上半支照 `main.rs:1905`（汇总在上：本行层级严格小于下一行）。
参考那边把方向写死成 `false`（`main.rs:1949-1952` 的 TODO），所以我们补了对称的下半支：
`summaryBelow=true`（Excel 缺省）时深度是在**上一行**那一边更深，从上一行落进汇总行那一刻
就是这一组的开头。两支都用严格小于——层级往下那一行自己归上一组管，再给一枚钮就重复折叠。

`m.summaryBelow` 的唯一出处是 `GetSheetProps` 的 `OutlineSummaryBelow`（`model.go:118-124`），
属性没写按 Excel 缺省 `true`。注意 XML 侧的坑：`<sheetPr>` 必须是 `<worksheet>` 的子元素且排在
`<sheetViews>` 之前，写歪了 excelize 静默丢掉（夹具 `e2e/lib/make_xlsx.js` 里那条注释就写着这事）。

## 4. 文件里就折着的那一组：只计数，不给钮

`collapsePlan` 里 `CollapsedInFile`（`outline.go:134-142`）＝ 区间内每一行都在 `hiddenRowNums` 里。
上纸那一头 `html.go:197` 判 `ok && !g.CollapsedInFile` 才画钮——**一枚点开什么也变不出来的钮是假旋钮**。
这一枚事实必须有出口，否则用户只剩「有分组却没读」这一种误解，于是警告有两句：

| 警告 | 出处 | 没有它会怎样 |
| --- | --- | --- |
| `有 N 行写着分组层级，页面上给了 M 枚折叠钮（折叠方向按文件里的 outlinePr@summaryBelow=X）` | `html.go:60-62` | 读了不上纸＝暗读数（G13） |
| `另有 K 组在文件里就是折叠状态：…所以那几组没有钮` | `html.go:63-69` | Excel 里「分组」这一步默认就藏明细，真稿子常见（G14） |

`levelsRead` 那一道闸（`html.go:57-59`）别用 `rowLevels==nil` 代判：空 xlsx 同样是 nil，
那句 .xls 的欠账就会对着 xlsx 说（`TestRenderEmptyXlsxSaysNothingAboutXls`）。

## 5. 前端：一枚不发补丁的钮

`officeOutlineToggle`（`15c-office-xlsx.js:327`）只动 DOM：给区间里的 `<tr>` 加/去 `hidden`，
并把「谁折的」记在行上（`data-ol-by`）。两条入口共用它：`officeCellPick` 里按类名先认一遍
（`:83`，它在 `td.ws-cell` 那次查找**之前**，否则点行头里的钮会因为 closest 不到格子而 return），
以及 `officeXlsxBind` 挂在纸面上的 `keydown`（`:294`，Space 与 Enter；挂纸面不挂钮，因为每次重画
换掉整批节点）。

折叠那一路有一句 `if (tr.hasAttribute('hidden')) continue;`（`:351`）。它照的是参考那边
`collapse_group` 把 `currently_hidden_fn` 递进闭包的口径（只隐此刻可见的行）。少这一句的后果
本轮实测抓到过：外层一折就把内层那两行的归属改成外层，再展开外层就把内层刚折的明细全放出来。
展开那一路反过来只放开 `data-ol-by` 等于自己这一枚 `data-ol-sum` 的行——对应 `CollapseTracker`
的第二本账。行号→`<tr>` 只在**这一张表**里找（`section.ws-sheet`）：一个工作簿里几张表的行号各自数。

## 6. 皮的分工（三条，一条都不许多出处）

1. 钮 `position: absolute` + `right: 1px`（`24-doc-grid.css:98-117`）＝参考那一条
   `bx_local = cw_px - btn_size - btn_margin`；尺寸 16px 取的是参考那条 clamp 的上界
   （`((ch_px-2).min(cw_px-2).clamp(4,16))`，浏览器这边行高归 CSS 管，没有逐行像素可量）。
2. 定位父是行号格自己那条 **inline** `position: sticky`（`html.go:182` 无条件 force）。
   CSS 里因此**不许**再写一条 `.ws-row-head` 的 `position`——本批次开工时写过一条，已删，
   围栏 ㉓ 与台账 F10 盯着它别回来（sticky 与 relative 一样算已定位，够用）。
3. 折叠靠 `tr[hidden]`，而这一层没有全局 `[hidden]` 兜底，所以那条必须是
   `display: none !important`（`:121`）。F11 与 F13 两格钉的是「值」与「有没有」。

## 7. 账面（每格都能现算）

| 资产 | 数字 | 怎么重算 |
| --- | --- | --- |
| Go 包内本族用例 | 13 | `grep -c "^func Test" src/internal/sheetproc/outline_test.go` |
| 与 Rust 裁判的差分 | 841 格 / 229 命中 | `grep -vc '^#' src/internal/sheetproc/testdata/outline_golden.txt`；`grep -v '^#' 同一份 \| awk '{print $NF}' \| grep -cx 1` |
| 围栏 ㉓ | 327 行 / 5 条判据 | `wc -l src/internal/web/static_office_xlsx_outline_fence_test.go` |
| e2e V 组 | 11 条 | `grep -c "'V" e2e/verify_office_view.js` 的 V1~V8 那一段（整窗套件本轮 `RESULT: PASS=180 FAIL=0`） |
| 变异台账 | 31 格 = 27 抓 + 2 阴性对照 + 2 尺子边界 | `python scratch/outlinemut/run_all.py`（`ledger.md` 由脚本写） |

夹具是 `e2e/lib/office_fixtures.js` 里的 `OL_FIXTURE`（两张表：`分组在下` 11 行含一组藏在文件里、
`分组在上` 6 行）。它单独成一份 `outline_group.xlsx` 而不并进 `GRID_FIXTURE`：加一张表会让
E1 那两条「表数＝页签数」的判据红，而那两条与这一族无关。

台账里两条 `survive` 是**尺子的边界**不是漏掉的坏法：E1/E2 改的是 e2e 比较式（V1 的
`b.sum > b.end` 与 V2 的逐行层级），文本围栏钉的是式子在场、不是它算得对——能抓它们的是
浏览器那一跑本身。

第一轮 F11 存活过，抓出来的不是 e2e 也不是产品，是围栏自己：那两句 `tr[hidden]` 判据当时嵌在
「选择器里含钮类名」那道闸里面，而 `tr[hidden]` 那条规则不含类名 ⇒ 整段是死码。已把两条提到
与类名闸平级，并补一条「认出的 `tr[hidden]` 规则必须恰好 1 条」的计数闸（F13）。

### 7b. 收尾的回归复跑（2026-11-04，逐本 rc=0）

这一批动了四处**共用面**——`sheetproc/html.go`、`sheetproc/model.go`、`15c-office-xlsx.js`、
`24-doc-grid.css`（那张 CSS 三形共用）。台账逐格还原只证明源码干净，不证明相邻那几本账的锚点没漂，
所以复跑是这一步的全部内容：

- `xlsxstylemut TOTAL=10 MISMATCH=0`／`xlsxbordermut 16 caught=12 ctrl=2 limit=1 equiv=1`／
  `xlsxdecmut 27 caught=23 ctrl=2 equiv=2`／`pptxstylemut 16 caught=14 controls=2`／
  `pptxrotmut 11 caught=9 controls=2`／`docxnummut 23 格`（`baseline_pass=188`，两条存活是登记的 N12/N21）／
  `docxthememut 24 caught=18 ctrl=2 limit=3 equiv=1`，外加 `cmtmut` 整本 rc=0。
  逐本与本批开工前记录的账面一致，**没有 killed 变 alive**。
- 整窗 e2e 是**重新构建之后**跑的：`cd src && go build -o ../tmp/server_ol2.exe ./cmd/server`，再
  `MOWEN_E2E_BIN='D:\dev\gencode\workspace\agent\grok\mowen-go-v\tmp\server_ol2.exe' bash e2e/run_office_view.sh`
  ⇒ `RESULT: PASS=180 FAIL=0`。先查过一次 `find src -type f -newer <旧 exe>`，它点名了本批那五枚文件——
  那是台账逐格还原把 mtime 推后了（字节按 sha256 复核过一致），**所以 mtime 不能当新旧尺子，只能重构建再跑**。
- 办公窗与老预览那一族围栏同跑：`go test ./internal/web/ -count=1 -run 'TestStaticOffice|TestStaticDoc|TestGridCss|TestGateWarning'`
  点名全绿，其中 `TestGridCssTouchesOnlyTheThreeDocumentedInsets` 钉的正是本批加进 `24-doc-grid.css`
  的那几条规则没越界。同批 `TestNoOversizedSourceFiles` 红的是四枚既有超标件
  （indra 两张表 1505/1968、`slideproc/objects_test.go` 1008、`12-bind.js` 1016），
  与本批无关——本批最大那份是新围栏 327 行。

## 8. 欠账与刻意不做

- **.xls（BIFF8）的行分组层级没接**：那一族的行记录里没有解析 `outlineLevel`，
  所以 `.xls` 走 `levelsRead=false` 那一句警告（`html.go:57-59`），页面上不画钮。
  要接就得动 BIFF 的行记录解码，属另一批次。
- **隐藏行不上纸**是既有口径（`html.go:46-49` 那条警告交代），所以「文件里就折着」的那一组
  展不开——这是 §4 那条裁定的前提，不是遗漏。
- **层级越界回 0**（`outline.go:87-92`）与参考的 `unwrap_or(0)`（`main.rs:1941-1943`）同口径，
  别改成回 -1 或报错：那会把「表外」读成「层级很深」。
- 折叠钮**不落盘**：页面上折起来的样子不写回文件（参考那边同样只改视图状态）。要持久化
  就得写 `outlineLevel`/`hidden`，那属结构写引擎那一族（待裁，见项目记忆「批次 32」）。
