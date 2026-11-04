# 批次 49 · 真稿子驱动的读侧特征审计（pptx / docx / xlsx）

批次 47 修的那枚 rot 属于「文件里真写着、我们读了却没画」；批次 48 那本筛子只查
「读进来的字段有没有读者」，它查不出**压根没去读**的特征。这一批从另一头数：
拿本机真稿子里出现过的 OOXML 元素名与属性名，逐枚问「读侧认不认它」，再逐枚手工复核——
因为这一问法本身有四类失明（§4），不复核就必然报假案。

产品码这一批**一行没动**：产出的是一份复核过的缺口清单与三道待裁（§7）。

复算：

```
python scratch/officefeataudit/feat_scan.py      # 名字对名字：CODE / COMMENT-ONLY / ABSENT
python scratch/officefeataudit/path_probe.py     # 同一批可疑名：祖先链 + 部件类别
```

---

## 1 语料与它的薄

只数 Word/Excel/PowerPoint 自己存出来的包，**排除** `e2e/**`、`fixtures/**` 与
`.mowen/work/uploads`（拿自己写的东西证明自己读得全是同义反复）。

| 形 | 真稿子 | 解析的部件 | 数到的元素名 | 属性名 |
|----|--------|-----------|-------------|--------|
| pptx | 4 | 55 | 171 | 117 |
| docx | 7 | 24 | 190 | 139 |
| xlsx | **1** | 4 | 50 | 56 |

xlsx 只有一份真稿子，所以那一带的读数**不作结论**，只登记（§6）。

## 2 第一把尺子的账面

判决三档：`CODE`＝名字出现在读侧包的代码字面量里；`COMMENT-ONLY`＝只在注释里被提到；
`ABSENT`＝整包一次没出现。

| 形 | 元素 CODE/注释/缺 | 属性 CODE/注释/缺 | 读侧词汇表（代码/注释） |
|----|------------------|------------------|----------------------|
| pptx | 102 / 5 / 64 | 50 / 6 / 61 | 343 / 569 |
| docx | 113 / 3 / 74 | 59 / 6 / 74 | 461 / 854 |
| xlsx | 15 / 7 / 28 | 6 / 7 / 43 | 132 / 503 |

## 3 第二把尺子给出的定位（祖先链 + 部件类别）

| 特征 | 次数 | 父链 | 层 |
|------|------|------|-----|
| pptx `prstDash` | 160（内容层 145） | `tc > tcPr > lnL/lnR/lnT` | 表格格边框 |
| pptx `headEnd`/`tailEnd` | 126 / 138 | 同上 | 同上 |
| pptx `custGeom`→`pathLst`→`lnTo`/`moveTo` | 9 → 9 → 246/51 | `sp > spPr > custGeom` | 真自定义几何 |
| pptx `foregroundMark`/`backgroundMark` | 337 | `imgLayer > imgEffect > backgroundRemoval` | 「移除背景」编辑效果 |
| pptx `spAutoFit` | 92 | `sp > txBody > bodyPr` | 形状随文字长高 |
| pptx `outerShdw` | 34（内容层 29） | `r > rPr > effectLst`、`pic > spPr > effectLst` | 阴影 |
| pptx `lvl1pPr` | 112（`lstStyle` 92） | `sp > txBody > lstStyle` | 形状局部层级默认 |
| docx `trHeight` | 25 | `tbl > tr > trPr` | 表格行高 |
| docx `tcMar` | 16 | `tr > tc > tcPr` | 格内边距 |
| docx `txbxContent` | 12 | `wpc > wsp > txbx`、`pict > group > rect > textbox` | 文本框正文 |
| docx `bookmarkStart` | 9 | `document > body > p` | 内部链接落点 |
| docx `hyperlink`（带 `fldChar`） | 16 / 33 | `body > p`、`p > hyperlink > r` | 链接与域 |
| docx `lastRenderedPageBreak` | 26 | `body > p > r` | Word 存下的分页提示 |
| docx `tab` | 1881 | `body > p > r` | 制表符 |

## 4 这把尺子的四类失明（每类都有反证，不复核就会报假案）

**A 走库不走属性名。** xlsx 的行高、隐藏行、冻结窗格全部经 excelize 取：
`internal/sheetproc/model.go:131`（`f.GetRowHeight`）、`:127`（`it.GetRowOpts().Hidden`）、
`:261-263`（`f.GetPanes` → `frozenRows/frozenCols/frozenAnchor`），落纸在
`internal/sheetproc/html.go:136-137`、`:72-74`。所以 `ht`、`customHeight`、`pane`、`si`、`t`
被判 ABSENT 全是假阳。**这一族的 xlsx 读数一概不作结论。**

**B 「只在注释里」不等于说了没做。** `outerShdw`、`custGeom` 在注释档/缺席档，但
`internal/slideproc/appear.go:150` 与 `:175-176` 真去摸 `effectLst`/`custGeom`，
`internal/slideproc/deck.go:24`（`effRef`）与 `:69-76`（`sumPrst + custGeom`）把数落到页面上点名。
它们的真实身份是**已命名的边界**，不是漏读。

**C 拼出来的名字看不见。** `lvl1pPr` 判 ABSENT，而
`internal/slideproc/text.go:216` 是
`container.FirstChild("lvl" + strconv.Itoa(lvl+1) + "pPr")`——字符串现拼，字面量里永远没有它。
`docx` 那侧同理：段落边框/格边框的读点在分包里
（`internal/wordproc/impl/docx_objects.go:460`、`impl/docx_html.go:424`、`:475-491 borderKind`
把 `dashed/dotted/double/triple` 映射成 CSS，`spi/format.go:261`），只在
`internal/wordproc/` 顶层 grep 会全空。

**D 嵌套段落照收。** `internal/docproc/ooxml/words.go:41` 那句「含表格单元格与**嵌套控件里的段落**」
是真的：块序列 = `Filter(elems,"p")`（同文件 `:37`）。所以 Word 文本框（`w:txbxContent`，真稿子里 12 处）
里的字**不会丢**，它们按文档序进正文流——坏的是框的位置、底纹与绕排没画，不是内容没了。
这一条我在报「内容丢失」之前专门验过，否则会误报成最重的一档。

## 5 复核后仍然成立的读侧缺口

| # | 形 | 特征 | 我们的现状 | 参考盘证据 | 档 |
|---|----|------|-----------|-----------|-----|
| 1 | pptx | 表格格边框整族：`a:lnL/lnR/lnT/lnB` 的色、粗、**虚线**、箭头 | `internal/slideproc` 无子包，全树对这四个名字与 `prstDash` **零产品读者**（`prstDash` 整仓只出现在一处测试夹具字符串里：`fixture_test.go:857`），描边只走主题引用 `a:lnRef`（`appear.go:42`、`color.go:276`） | 盘上只有 xlsx 的 `calc_apply_borders(sheet,r1,c1,r2,c2,mode,style,color)`（`crates/doc-core/src/session.rs:1805`）与那枚 `border_all.svg` 钮（`ui/ribbon/CalcRibbonHome.slint:193`）；pptx 表格边框零证据 | **C**（盘外内核才有） |
| 2 | docx | 表格行高 `w:trHeight` ×25、格内边距 `w:tcMar` ×16 | `internal/wordproc` 全树 grep 两词为空（只读 `w:tblHeader`，`impl/docx_objects.go:427`） | `get_row_height_pt` 存在但参数是 `sheet_idx`（`session.rs:1388`）＝ xlsx 那一族；docx 侧无 | **C** |
| 3 | pptx | 形状随文字长高 `a:spAutoFit` ×92 | 只读 `a:normAutofit@fontScale`（`internal/slideproc/model.go:115-116`、`html.go:433-435`） | 盘上无 autofit 读者 | **C** |
| 4 | docx | Word 存下的分页提示 `w:lastRenderedPageBreak` ×26 | 断点只认 `w:pageBreakBefore` 与段内 `<w:br w:type="page"/>`（`impl/docx_measure.go:352-362`、`:469-474`） | 无 | **C**·且是提示不是命令（会陈旧） |
| 5 | pptx | 真自定义几何 `a:custGeom` 路径（9 枚形状 / 246 段 `lnTo`） | 检测并点名，按外接矩形画（`appear.go:175-176`、`deck.go:69-76`） | 盘上零路径读者；但**数据就在文件里**，不像 `prstGeom` 要盘外的预设表 | **C**·代价比批次 46 低 |
| 6 | docx | 内部链接落点 `w:bookmarkStart` ×9 | `impl/docx_objects.go:90-93`：`w:anchor` 那种链接回空串并计 `anchorLinks`，书签不读 | 无 | 已计数的刻意边界 |
| 7 | docx | 文本框的版面（`wps:wsp`/VML `v:rect` ×6+6） | 正文照收（§4-D），框不画 | 无 | **C** |

## 6 xlsx 这形不作结论

一份真稿子 + 全部读数经 excelize 中转（§4-A）⇒ 这把尺子对 xlsx 只能列出「名字」，
不能列出「缺口」。要审 xlsx 得换成**行为差分**：拿真表在 Excel/我们的预览两边量同一格的
行高、边框线型、条件格式，再比读数。

## 7 交给 Alen 的三道裁定

1. **#1 pptx 表格格边框**（本批唯一会影响一整页观感的缺口：真稿子里 145 处内容层虚线全落在表格）。
   参考盘上属 C，但仓内已有两份同族实现可照搬口径（docx `borderKind`、xlsx `styles.go:60-66` 线型配表）。
   做与不做请裁——做就按批次 47 的三把尺子（Go 判据 + 真浏览器 e2e + 变异台账）另开一批。
2. **#2 docx 行高与格内边距**：同样 C 档。裁「按参考项目＝不做」还是「按真稿子补」。
3. **#5 custGeom**：批次 46 判 `prstGeom` 为 C 是因为预设几何表在盘外；`custGeom` 的路径点写在文件里，
   不需要那份表。要不要单开一批把「外接矩形」换成真路径（SVG 直接落 `pathLst`），请裁。

另两件事保持现状、不在本批动：#6 书签（已计数、页面上看得见）、#4 分页提示（是 Word 的陈旧渲染提示，
照它翻页反而错）。

## 8 这一批没做什么

没改产品码，没加判据，没动台账——审计产出的每一条都要先过裁定才变成批次。
两把尺子留在 `scratch/officefeataudit/`，下次换语料（更多真 xlsx）可重跑。
