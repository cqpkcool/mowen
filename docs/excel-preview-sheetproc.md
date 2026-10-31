# Excel 预览这一族（.xlsx 五形 + 旧版 .xls，同一把尺子）

实现文档，写于 `src/internal/sheetproc/` 落地之后。规范/需求文档不是这一份。

## 1. 这一族做什么

文件弹窗里那枚「版式」页签，把一份 Excel 画成带版式的 HTML 网格：列宽、行高、合并、冻结、
填充、字体、边框、数字格式的**后果**。两件事它都不做：

- **不改文件**：这一格只画。写侧（`doc_write` / `doc_patch`）对 Excel 明确回不支持，理由写在
  `internal/docproc/impl/xlsx_model.go` 那条错误文案里（整表重写会掉公式、合并单元格与条件格式）。
- **不读正文**：Markdown 那一屏走 `docproc`，与这一族的 `sheetproc` 是两台机器。旧版 `.xls`
  只有版式读者，正文那一屏照旧说「不支持」——页面上那句是真的说出来了，不是空屏（判据见 §7）。

两路读者：

| 扩展名 | 读者 | 入口 |
| --- | --- | --- |
| xlsx / xlsm / xlt / xltm / xlam | excelize（OOXML 包） | `sheetproc.go` 的 `Render` |
| xls（BIFF8 旧二进制） | 本包自写的 BIFF8 读者（`biff_*.go`） | `sheetproc.go` 的 `renderBiff` |

两路在 `sheetModel` 那一刻合流，之后共用同一个 `html.go` 渲染器、同一份 `styles.go` 尺子、
同一本 `styleLedger` 账。**所以「同一种损失在两种文件里必须是同一句话」是结构上的必然，不是约定。**

## 2. 文件清单

产品码（`src/internal/sheetproc/`）：

| 文件 | 管什么 |
| --- | --- |
| `sheetproc.go` | 对外形状（`Options` / `Viewed` / `SheetBrief`）、两族清单 `xlsxFamily`+`legacyFamily`、`Owns`、`Render` 的分岔、`renderBiff` 的编排、`warnUnpaintable` 那唯一的出口 |
| `model.go` | `sheetModel` / `gridRow` / `gridCell` 这两路共用的页面模型，与 xlsx 那一路的取数 |
| `html.go` | 页面模型 → HTML（轨道、合并跨度、sticky 冻结、溢出裁剪 `spillsRight`） |
| `css.go` | 那一小撮 inline 样式 |
| `styles.go` | `styler` 接口（`get` / `xfAt`）、`styleLedger` 这本共用的账、xlsx 那一路的解衣器 |
| `biff_container.go` | 复合文件容器（CFB）→ 那一条 `Workbook` 流的字节 |
| `biff_records.go` | 记录框架（`le16` / `le32` / 记录切分） |
| `biff_book.go` | 全局区：BOF / CODEPAGE / DATEMODE / FONT / FORMAT / XF / PALETTE / SST / BOUNDSHEET；筛掉图表页与宏表并记成说明 |
| `biff_sheet.go` | 子流：单元格记录、COLINFO / ROW / 合并 / 冻结 → `biffSheet` |
| `biff_text.go` | 代码页解码、SST 富文本、代理对与转义 |
| `biff_style.go` | XF/FONT/FILL/BORDER/PALETTE 的位段 → `cellStyle`；`biffStyler` 与那份按表换掉的 `xfByRef` 索引 |
| `biff_model.go` | `biffSheet` → `sheetModel`（列宽梯子、行高回落、轨道、撞闸、合并、冻结） |
| `biff_numfmt.go` | 格式码 → 三族（常规 / 数式 / 日期）与那两笔账；`numberText` 折字 |

测试（同目录）：`fixture_test.go`（xlsx 夹具）、`biff_fixture_test.go`（synth 写字节 + 83 枚夹具）、
`biff_real_test.go`（真机读数出口）、`biff_test.go`（值层）、`biff_model_test.go`（几何桥）、
`biff_style_test.go`（衣服位段）、`biff_numfmt_test.go`（格式码与那本 golden）、
`render_xls_test.go`（**产品路径**：`renderBiff` 交出去的那份产出）、`render_test.go` / `html_test.go` / `styles_test.go`。

## 3. 路由：从页签显形到后端分派

三处出口，少改一处就会出现「后端读得动、页面上还说没有读者」这种两侧都不报错的症状：

1. `static/split/app.js/08-files-trace.js` 的 `DOC_EXT_RE`（含 `xls`）——决定文件行点开走不走文档弹窗；
2. `08e-doc-layout.js` 的 `LAYOUT_EXT_KIND`（`xls → 'xlsx'` 那一行别名）与那张表里 xlsx 那行的判据——
   决定「版式」页签显不显形、用哪个前端渲染器；别名住在前端是因为那张表的键名同时是 kind；
3. `internal/web/handler/doc_preview.go` 的 `layoutReaders`（`{"xlsx", Family()+LegacyFamily(), Owns}`）
   与 `layoutGrid` 里那一次 `sheetproc.Render`。

拒绝语那份六形清单由 `sheetproc` 自己报（`Family()` + `LegacyFamily()`），调用方不再抄字面。

## 4. 单位口径（一件事一把尺子）

- 列宽：文件里是「数字 0 的个数」。CSS 写 `calc(Nch + 5px)`，`ch` 就是当前字体里 `0` 的前进宽度，
  于是 Excel 那条 `px = round(N×mdw + 5)` 的换算发生在浏览器里、用真字体度量。前提是网格的
  `font-size` 必须等于这份工作簿自己的缺省字号（缺省样式的字体），见 `html.go` 里 table 那条 inline 样式。
- 行高与字号：磅（pt），直接落 CSS。缺省值不自己编，取 `GetRowHeight` / `GetColWidth` 回的本簿缺省。
- 冻结的两条偏移：列方向是若干条 `calc(Nch + 5px)` 之和，行方向全是磅，各自可加，不做第二次换算。

`.xls` 那一侧的列宽走的是那条四环梯子（`STANDARDWIDTH` → `DEFCOLWIDTH` → COLINFO → 回落常数），
住在 `biff_model.go`；四环各有判据（`biff_model_test.go` 的 G 族格子对应它们）。

## 5. 数字格式：档 B 的口径，以及两处为什么**不该**一样

`.xls` 里一格数字的显示文字 = `strconv.FormatFloat(v, 'f', -1, 64)`，也就是**文件里存的那个数本身**。
带格式码（千分位、货币、百分号、小数位、科学计数、文本 `@`）与带日期/时间格式的那些格，
**不折成 Excel 会显示的那一串**，而是按**格**记进两笔账：

- `styleLedger.rawNumber`（数式那一族）
- `styleLedger.rawDate`（日期时间那一族，页面上画的是那枚序列号）

出口由 `warnUnpaintable` 各说一句话，点名格数。**为什么两种文件在这一处形状不同**（这是实测的，不是猜的）：
excelize 的取数默认 `RawCellValue=false`（`excelize.go:84`、`rows.go:164`），所以 `.xlsx` 里同样的格
**早就被按格式码折过**了——页面上是 `03-15-23` / `1,234.50`，两笔账恒为 0，那两句话也不会说出口。
判据把这一条钉成两条测试：`biff_numfmt_test.go` 的 `TestXlsxNeverCountsRawNumbers`
（`.xlsx` 两笔恒为 0，且读数逐字钉住 `03-15-23` / `1,234.50`）与 `render_xls_test.go` 的
`TestRenderXlsWarnsRawFormats`（`.xls` 那两句按格数说出口）。

档 A（真按格式码折字的引擎）**没做**：那条路上的每一个格式码族都要自算对齐、负数括号、
颜色段与 locale，而折错的串是「替文件编内容」。要做的话得同时改上面那两本测试与
`warnUnpaintable` 那两句（口径整条换掉，不能只换一半）。

## 6. 画不出来的东西一律点名

`styleLedger` 一本账，两路共用同一个结构：斜线边框、点划线族、解不出色值的系统色、
上标下标、被裁的行与列、越界的共享字符串下标、没写上色的衣服……逐格累加，到出口一次说完。
两处各记一遍的症状是一格算成两处损失——所以计数只在「把值落进格子」那一处发生。

## 7. 判据（数目都能现算）

```
cd src && grep -rhoE "^func (Test|Example)[A-Za-z0-9_]*" internal/sheetproc/*_test.go | wc -l
```

2026-10-27 实测 **129** 条 `go test` 判据，其中 `.xls` 这一族在
`biff_test.go`(38) / `biff_style_test.go`(18) / `render_test.go`(17) / `html_test.go`(15) /
`biff_numfmt_test.go`(11) / `biff_model_test.go`(10) / `styles_test.go`(10) / `render_xls_test.go`(9)。
跑法：`cd src && go test ./internal/sheetproc/ -count=1`。

真产品路径（HTTP + 浏览器）在 `e2e/run_doc_layout_three.sh`：`.xlsx` / `.pptx` / `.xls` 三条形共用一趟，
`.xls` 那一段是 7 条判据（页签显形、正文那页明说读不出、纸面一枚单元 1 行 4 列、四格都画原值、
名单与状态栏同数、档 B 两句点名、Word 工具栏摘掉）。整套 2026-10-27 实测 **PASS=47 FAIL=0**。

## 8. 仓库外的四本验证资产

1. **差分账（值层）**：`scratch/xlsoracle/`。三条通道——
   `MOWEN_BIFF_SYNTH=<目录> go test ./internal/sheetproc/ -run TestBiffSynthFixtures` 落夹具字节，
   `MOWEN_REAL_XLS_DIR=<目录> go test ./internal/sheetproc/ -run TestBiffRealFileDump` 落真机读数，
   `python scratch/xlsoracle/oracle.py <file.xls> <out.xlrd.json>` 逐份取 xlrd 2.0.1 的读数，
   最后 `python scratch/xlsoracle/compare.py --dir <目录>` 逐字段比。
   `compare.py` 里的 `EXPECTED` 是**登记在册的刻意分歧**，不是白名单：没登记的差异判 UNEXPECTED，
   登记过而本轮没复现的判 STALE——账面落后于代码的那种绿比红更坏。
   2026-10-27 实测两本账面：真机语料 `files=22 match=22 differ=0`；夹具 `files=83 match=71 expected=12 differ=0`。
   语料目录在本机 `tmp/xlsfix/corpus`（22 份真机）与 `tmp/xlsfix/synth`（83 份夹具），都在 git 外。
2. **格式码 golden**：`python scratch/xlsoracle/numfmt_diff.py` 把 xlrd 的判决原样抄成
   `biff_numfmt_test.go` 里的 `biffDateGolden`（128 行、判真 20 行），同时核对内置号两张表
   （`code_keys go=36 xlrd=36`、`kind_keys go=74 xlrd=74`）。golden 由被移植的那份真实现产出，
   不是我复述规范造的。
3. **变异台账**：`python scratch/xlsmut/run_all.py`（先 `drycheck.py` 只核锚点）。
   2026-10-27 账面 **94 格 = 89 抓 + 5 存活 + 0 非法 + 0 与期望不符**；
   存活那 5 格是四格阴性对照 + `G16`（等价体，理由写在台账头部）。判决只认那一格自己跑出来的
   `go test` 输出，每格跑完立刻按内存原文还原并逐文件核 sha1。
4. **变异台账（.xlsx 那一侧的姊妹本）**：`bash scratch/sheetmut/run_all.sh`（37 格 = 3 对照 + 34 抓，`--dry` 现报格子清单）。它管 `model.go` / `html.go` / `styles.go` / `sheetproc.go` 这四份**两种文件共用**的产品码，所以这一族把底色那两笔账收进 `styleLedger.fillAccount`、把数字格式那半条判据收进 `numfmtNumeric` 之后，有 9 格靶子（S4 S8 S9 S10 S11 S12 S13 S14 与 `PKG_TESTS`）的锚点跟着改名——**靶子没命中时这本会直接 abort（`!! 靶子没命中`）而不是静默抓到**，这是它比旧本多出来的一道闸。
   跑之前先 `python tmp/xlsfix/check_sheetmut_needles.py`（现读现数每格靶子在四份文件里的命中数，除 U6 那条刻意 `sub g` 的双命中外必须全是 1）。2026-10-27 账面：37 格全抓/全绿，收尾四份 sha1 与开局一致。

## 9. 在册的 e2e 夹具 `e2e/fixtures/layout_legacy.xls`

- sha1 `aad11005286e0d36047ed2b6edf7f1ca6c01f23a`，5632 字节，跑套件时现算现比（在 `run_doc_layout_three.sh` 里）。
- 形状：一张「数字表」，第一行四格都存 `1234.5`，衣服依次是 常规 / 内置 14（日期）/ 内置 10（两位小数）/
  自定义 164（文件里那条 FORMAT 写 `"0.00%"`）。所以档 B 那两笔账是 2 与 1。
- 为什么在册而不在浏览器侧现造：旧二进制不是 zip，`make_xlsx.js` 那套 zip.js 只够 OOXML。
  它由 `biff_fixture_test.go` 的 `synth` 写出来，同一枚字节已经在 §8 那本差分账里按 xlrd 判过 MATCH。
- 字节换了就得重新按 BIFF 记录数一遍期望值，**不许只改 sha1 那一行**。

## 10. 已知不做 / 待裁

- **正文那一屏对 `.xls` 仍回不支持**（`files/doc` 那条 400，页面上看得见一句话）。相关的四处文案
  这一轮**刻意没动**：`internal/docproc/spi/spi.go:306`、`internal/tool/impl/doc_tools.go:54`、
  `internal/tool/impl/media_doc.go:29`、`docproc` 那一族的拒绝语。要改的是「正文读者」这件事，
  不是那四句话本身。
- `gridLines`（工作表的网格线开关）读出来了但没画：`biffSheet.gridLines=false` 时页面照旧画线。待裁。
- 档 A 的折字引擎（§5）。
- 写侧支持 `.xls`（不做，理由见 §1）。
- `.ppt` 旧格式是下一族（本份文档不覆盖它）。

## 11. 这一轮踩到的、下次还会踩的

- **`FORMAT` 记录必须排在 `XF` 之前**：`biffStyles.family` 问的是 `s.formats[formatKey]`，
  夹具里顺序写反了就读不到那条码（症状是「判成常规」，不是报错）。
- **`book.notes` 的出口次序**：那句「N 张登记在簿的不是工作表」是 `worksheets()` 在展开模型
  那一刻才补进去的，所以 `renderBiff` 里 flush 必须排在 `biffModels` **之后**。排在前头的版本已经
  被 `render_xls_test.go` 的 `TestRenderXlsCarriesReaderNotes` 与台账格子 `W02` 各钉一次。
- **判跨表那份索引（`xfByRef` / `useSheet`）的判据，要先证明右邻落在行外**：
  `spillsRight` 只有行尾那一支才回头问文件。这条是台账 `W09` 第一轮活下来的原因，
  修法是把列闸收到 1（`Options{MaxCols: 1}`）。
- **xlrd 的行为有四条只有实测才知道**，都记在 `biff_*.go` 的注释里并各自有 golden 行；
  别按规范文字重推。
- 环境变量驱动的落盘一律给 **Windows 绝对路径**（Git Bash 的 `/d/...` 会让 Go 侧写空文件）；
  跨工具传中间文件也别指望 `/tmp` 是同一处（node 会按当前盘符解析成 `D:\tmp`）。
- 控制台是 GBK：`compare.py` 与 `run_all.py` 的输出行都刻意保持 ASCII，判决要读文件而不是读控制台。
