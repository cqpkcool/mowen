# 办公窗 xlsx 格子样式写侧（15 枚字段）与增减小数位那一族

本文是实现文档（不是规格）：记录 `internal/sheetproc` + `internal/web/handler/doc_preview.go`
+ `split/app.js/15h-office-xlsx-style.js` 这一条写链**当下真正长什么样**、每条判据住在哪个文件、
以及账面数字怎么现量。规格口径在 `docs/excel-preview-sheetproc.md`（读侧那一半）。

参考项目对照：`D:\dev\gencode\workspace\agent\grok\agent\doc\roe-desktop`
（Rust/Slint）。增减小数位那一族移植的是它的
`crates/slint-shell/src/ribbon/calc_home.rs`（按钮分派 `:42` → `step_decimals` `:753` →
`adjust_decimals` `:721`）。

---

## 1. 一条写链的三个通道，互斥

出口是 `POST /:id/files/doc-format`，请求体只能填一种：

| 通道 | 谁消费 | 文件 |
| --- | --- | --- |
| `patch` | docproc `CapPatch` | `internal/web/handler/doc_preview.go` |
| `cell` | sheetproc `ApplyCellStyles` | 同上 + `internal/sheetproc/styleedit.go` |
| `deck` | slideproc | 同上 |

`cell` 通道在册的键**恰好 15 枚**（现量：
`grep -c '{name: "' src/internal/web/handler/doc_preview.go` → 15）：

```
bold italic wrap underline family color fill h_align v_align size_pt
num_fmt border_top border_bottom border_left border_right
```

引擎入口是 `sheetproc.ApplyCellStyles(fileAbs string, edits []CellStyleEdit) (*StyleReport, error)`；
`StyleReport{ Applied []string; Warnings []string }`。响应里那个 `canStyle` 旗标的唯一出处是
`sheetproc.CanStyle(path)`，别处不再判第二遍。

「取消」的口径：**在场 ≠ 没给**。加粗再按一次发的是 `bold=false`，边框再按一次发的是
`border_*=none`，数字格式回常规发的是 `num_fmt=General`——写成"这次没给"的话，第二次按下去没反应，
而这一形状上唯一能抓到它的腿是 e2e 的 K4（见 §4）。

## 2. 为什么增减小数位发的是**成品码**，不是当前码

页面上那两枚钮（增加小数位／减少小数位）改的是**格式码**而不是值。若让前端把当前码发回来、
自己数那几个 `0`，就多出第二把尺子：格式码有四族根本不该动（分号多段、引号字面、`@` 文本、
日期与科学计数那带字母的），而且码串有两处出处（`.xlsx` 住在 `Style.CustomNumFmt`，
`.xls` 住在 FORMAT 记录表，内置号那张表共用）。分叉的症状是"点一次、纸面上多出来的位数
与刚写进文件的那串不符"。

所以链路是**引擎现算、页面只搬**：

1. `numfmtCodeOf(key int, fileCode string)`（`numfmtstep.go`）把这一格穿的格式号解成一条码串，
   次序与 `biffStyles.family` 一致：**文件的码 > 内置表 > `General`**。真机 Excel 会替内置 5 号写
   人民币、替 22 号写本地化串，所以文件里那一条才是这张表用的那一条。
2. `stepDecimals(code, ±1)`（同一份，移植 `calc_home.rs:766-776` 的三条判决）回该发出去的那一整条码。
3. 渲染出口 `html.go` 把结果挂在 `<td>` 上：`data-nf-plus` / `data-nf-minus`，
   **两枚各自**只在「真的换出一个样子」时才挂（`plus != code` 才写 plus）。常规整数格只有加位那枚；
   `0%` 只有加位那枚；到上界 `0.0000000000` 只有减位那枚。
4. 挂不挂的门槛是 `st.numfmtIsNumeric || looksNumeric(c.text)`：普通文字格与空白格挂上去，
   按下去改的是文件里的一个形状而屏上什么都不会变——那是本族反对的那类假旋钮
   （参考项目在同一场合是"按下去直接 `return`"，这里把它前移到页面上看不见）。
5. `15h-office-xlsx-style.js` 的 `officeXlsxNumfmtGroup` 只做三件事：`getAttribute` 读到串就画那枚钮、
   按下去 `officeStyleSend(anchor, { num_fmt: <同一串> })`、`title` 里拼上那一串成品码。
   这片 JS 里**不许出现**格式码算术（`repeat(` / `padEnd` / `padStart` / `split(` / `slice(` /
   `indexOf(` / `'.'` 全是禁用串，围栏现查）。

## 3. 三本尺子，各处只有一把

| 问题 | 唯一出处 | 现量方式 |
| --- | --- | --- |
| 判决对不对（该给哪串、该拒哪条） | 参考项目的 Rust，**不由本仓复述** | `testdata/decimals_golden.tsv`，108 行（现量：`grep -c -v -E '^(#\|$)' src/internal/sheetproc/testdata/decimals_golden.tsv`）。生成：`python scratch/nforacle/gen_oracle.py`（把那两条函数逐字节切出来编译成 Rust 跑） |
| 码串从哪来 | `numfmtCodeOf` 一份，两个解衣人（xlsx / biff）各传自己那份 | `TestNumfmtCodeOfOrder` + `TestBiffAndXlsxResolveSameCode` |
| 挂不挂在格子上 | `html.go` 那一块 | `TestRenderCarriesDecimalSteppers`（八格夹具各钉一件事，含 A8＝小数位已到上界） |

### 3.1 差分基准里那一条刻意不同判

`(dir=-1, code="General")`：裁判给 `"0"`，本仓不写。原因是那一份的入参是 `Option<String>`
（文件有没有写过 `num_format`），而 `numfmtCodeOf` 的第③支把"没写过"与"写了 General"压成同一条串——
压成同一条就没有两种行为可言，本仓选"不写"那一支（预览页的减一位在常规格上本就画不出差别）。
这条豁免**不是放过**：测试当场断裁判给的值必须是 `"0"`，裁判行为一变这一处就该重谈；
并且 `diverged` 必须恰好 1，基准被抄短或重生成漏了用例都会在 `rows < 80 || diverged != 1` 这里红。

覆盖面另有自己的判据：`biffBuiltinFormatCode` 里每一枚码都必须在基准里被问过至少一次。

### 3.2 基准里几条真实形状（都是裁判自己给的，不是本仓编的）

- `# ?/?`（分数格式）加一位 → `#.0 ?/?`，减一位 → 原样。参考项目就这么算，本仓照搬并把它钉进基准；
  这条不是本仓的"改进"，是**两边同判**的证据。
- `_(* #,##0.00_);_(* (#,##0.00);_(* "-"??_);_(@_)` 这类会计式多段码：两个方向都 `None`（分号拒）。
- `#,##0.0??` 里的 `?` 不在拒收集合里，当作后缀原样带回：`#,##0.00??` / `#,##0??`。
  **`?` 与 `*` `_` 都不拒**——拒收集合恰好是那五枚 `;` `"` `@` `\` `[`（`adjustDecimals` 开头那行）。

## 4. 验证资产（六本，全在盘上）

| 资产 | 位置 | 内容 |
| --- | --- | --- |
| 围栏 ㉒ | `src/internal/web/static_office_xlsx_numfmt_fence_test.go` | 三条腿：① Go 发射的属性名集合与 15h 读的名字集合**逐字相等**（少一枚、多一枚、同名读两遍都红）② 读进来的那串必须原样发进 `num_fmt`（`var X = td.getAttribute('data-nf-…')` ↔ `officeStyleSend(…, { num_fmt: X }`）③ `title` 里必须拼上那一串（`+ v`）。两头各有正对照：属性名是从 `html.go` 里含 `fmt.Fprintf` 的行现读的，读到不足两枚直接 `Fatalf`；`strings.Repeat("0", n)` 若不在 `numfmtstep.go` 也 `Fatalf`。 |
| 围栏的编号与分片 | ⑱（xlsx 样式键名与 handler 那张表的比对）住在 `static_office_view_tab_fence_test.go`，现量 956 行（`wc -l` 可复核）；**㉒ 新立一份** `static_office_xlsx_numfmt_fence_test.go`，现量 158 行 | 不是为省行：`TestNoOversizedSourceFiles` 把测试文件也算进 1,000 行的闸，⑱ 那份再加两格就顶线；而 ㉒ 问的确实是另一句话（"格式码怎么变一位，只有一个地方知道"）。整族编号↔文件的映射以各份文件头为准，本文不抄第二份 |
| sheetproc 单测 | `numfmtstep_test.go` | `TestStepDecimalsMatchesOracle`／`TestNumfmtCodeOfOrder`／`TestBiffAndXlsxResolveSameCode`／`TestRenderCarriesDecimalSteppers`／`TestDecimalStepperClosesTheLoop` |
| 闭环那条 | 同上最后一格 | 从渲染里**读出**发射的那串 → 当 `num_fmt` 真写回文件 → 重新渲染：文本必须变、必须带小数点、`ParseFloat` 仍等于 1234、且此时才挂出 `data-nf-minus`。这一格钉的是"挂上去的那一枚其实是装饰" |
| e2e | `e2e/run_office_view.sh` → `verify_office_view.js` | X0～X5。X3＝常规格只有 plus；X4＝按 `of-xs-nf-inc` 后文本变了且 `Number(text.replace(/,/g,''))===1234`、此刻才挂 minus；X5＝**重新点那一格**再按 `of-xs-nf-dec`，回原样。本轮实测 PASS=126 FAIL=0 |
| 变异台账 | `scratch/xlsxdecmut/run_all.py` | 27 格 = 23 抓 + 2 阴性对照（只改注释）+ 2 等价体。账面上 `ledger.md` 由脚本自己写，格子清单来自 `CELLS`，不手抄 |
| 邻居三本（回归） | `scratch/xlsxstylemut`（10）／`scratch/xlsxbordermut`（16＝12+2 对照+1 尺子边界+1 等价）／`scratch/pptxstylemut`（16＝14+2） | 本轮复跑全对得上 |

台账里两条**等价体**（抓不住是应该的，如实记着，别再补刀）：

- `A4`（`\` 那道拒收）与 `A5`（`[` 那道）：删掉之后 108 行基准全绿。原因是夹具取值域退化——
  真实码串里带 `\` 或 `[` 的那些**同时带分号或引号**（条件格式与转义字面总是和多段码一起出现），
  前一道门先把它们拒了，后一道从没被执行过。要钉它们得先造出"只含 `\` 不含 `;` `"``" 的码"，
  而那串在 Excel 里不是合法格式码，编出来就是假夹具。

跑台账的口令（每格带 `-count=1`、跑前先无变异基线全绿、每格还原后按 sha256 复核）：

```
python scratch/xlsxdecmut/run_all.py          # 全跑；--dry 只验锚点
```

## 5. 重跑这一族要动的东西（顺序有讲究）

1. 改 `numfmtstep.go`／`html.go` → `cd src && go test ./internal/sheetproc/ -count=1 -run 'Numfmt|Decimal|Render'`。
2. 加/改发射的属性或 15h 的读法 → 再跑 `go test ./internal/web/ -count=1 -run TestStaticOffice`。
3. 改前端分片（`go:embed`）→ **必须重新 `go build`** 再跑 e2e，否则跑的是旧 exe，新判据恒红；
   `MOWEN_E2E_BIN=` 要与命令同行且给**绝对 Windows 路径**（`source lib/harness.sh` 那一刻就定死）。
4. 改 `adjustDecimals`/`stepDecimals` 的判据 → 先 `python scratch/nforacle/gen_oracle.py` 重抄基准，
   再跑台账；基准与代码同时改等于没测。

## 6. 数字怎么来的（别抄本文）

本文里 15／108／27／126 这四个数都是 2026-11-03 本轮实测。它们是**读数不是契约**：
改完请按 §4 与 §5 的命令现量再写，抄上一轮的数会造出可信的假红。
