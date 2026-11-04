# 三形读侧模型的「读了却没上纸」消费审计（批次 #48）

日期：2026-11-04。未提交。**本批不改产品码**——它是一把筛子与一本账面，结论是阴性。

## 1. 为什么要有这一本

批次 #47 那枚 `a:xfrm@rot` 的坏法不是「读不到」，是**读进了 `frame.rot` 却没递到五族 CSS**
（那一块住在 `switch sh.kind` 之后，`pic`／`table` 两支提前 return 绕过了它）。
这类坏法在行为用例里是隐形的：测试只覆盖「已知的字段」，而「没人再读的字段」没人给它写用例。
于是把三形读侧模型的**每一枚字段**的消费点数一遍，让「只有解析赋值、没有读者」自己浮出来。

## 2. 筛子与复算

`scratch/pptxdeadaudit/dead_read.py`（一本脚本管三族）：

```
python scratch/pptxdeadaudit/dead_read.py internal/slideproc
python scratch/pptxdeadaudit/dead_read.py internal/wordproc
python scratch/pptxdeadaudit/dead_read.py internal/sheetproc
```

口径：定义在「被测包」里找，消费点在 SCOPE 列的那几枚包里找；
「消费」＝出现 `x.field`，且后面不跟 `=`/`+=`/`++`/`--`、不是结构体字面量里的 `key:`；
前面必须有 `.`（否则同名局部变量与形参会混进来）。**这是筛子不是判决**：每条命中都手工复验过。

## 3. 账面（现量，不是回填）

| 族 | 建模的结构体 | 字段数 | 扫到的 .go | 筛出的可疑 | 人工复验后的判决 |
|---|---|---|---|---|---|
| pptx | `frame shape txBox paraRes runRes tableRes picRes` | 62 | 208 | **0** | 全数有读者（#47 修完之后这一族才干净：`rot`/`flipH`/`flipV` 的读者是 `html.go`） |
| docx | `ParaLayout CharLayout TableCell TableLayout TableRow ImageLayout HfLine HfStyle NumRef numMark DefaultsRead SectionLayout PageSetup Layout` | 116 | 274 | 2（`Extent`／`HasSpacing`） | **都不是活缺陷**：两枚都被测试读着（`docx_layout_test.go:82`、`:57`、`docx_style_chain_test.go:199`），产品侧无读者 ⇒ 属「测试钉住的死重」，见 §5 |
| xlsx | `Sheet sheetModel cellStyle CellStyle gridCell gridRow mergeBounds` | 63 | 187 | 1（`colCount`） | **筛子误报**：`colCount` 的读者是 `biff_model.go:168-169` 的 `make([]float64, colCount)`，裸名不带点，被「必须有 `.`」那条口径放过 |

`CONSUMED_ONLY_INSIDE_DEF_FILE` 那一栏（xlsx 六枚：`Border*`/`HAlign`/`VAlign`/`Wrap`）不是问题：
它们住在 `styleedit.go` 的**编辑补丁**结构上，写侧与结构体同文件，读者本来就该在同一枚文件里。

## 4. 两条筛子自己的坑（记下来，下一轮别再当产品缺陷报）

1. **SCOPE 写窄了会误报**。第一轮 SCOPE 只有「读侧 + 发射侧 + web」，于是 `HasOffset` 与 `PageField`
   被报成死读——它们的读者在 `internal/loop/nodes/word_template.go:343`／`:248`（模板节点那一路）。
   现在 SCOPE 含 `internal/loop`／`internal/tool`／`internal/docproc`。
   并且脚本会先数每枚 SCOPE 目录的文件数（`SCOPE_COUNTS`），任一目录收成 0 就退出码 2——
   目录名写错会让「全都有消费」变成假绿，这条守卫比结论本身重要。
2. **只认 `x.field` 会漏裸读**。`colCount` 那一枚就是这么误报的；所以脚本现在把
   「没有点读者但有裸同名出现」单列 `MAYBE-BARE`，而不是直接算死读。

## 5. 交给 Alen 裁的两条（本批不动它们）

1. `spi.CharLayout.Extent`（`impl/docx_measure.go:551` 现算 `utf8.RuneCountInString(text)`）——
   产品侧零读者，只有 `docx_layout_test.go:82` 读它。要么删掉这一位（动的是 `spi` 公开结构 ⇒ 契约面），
   要么把它接到真读者（候选：字数/字符数那一格，现在 `15e` 的字数统计是纸面现量的）。
2. `spi.ParaLayout.HasSpacing`（`impl/docx_measure.go:515`）——「段间距在场标记」，
   产品侧零读者，只有两行测试读它。信封里已经有同类先例（`doc_preview.go:845` 发 `has_doc_grid`），
   补一枚 `has_spacing` 就能让 ribbon 在「文件写了 0 磅」与「文件没写」之间分清；
   但今天 ribbon 的那两框吃的是纸面计算值 `margin-top`（`15e-office-docx-tabs.js:738` 那句口径 ③
   「留空与 0 分家：读不出是空框，0 是文件里真写了 0」），
   症状上并没有错，所以这是**要不要多给一枚证据**的问题，不是修坏法。

两条都不在「参考有什么」的清单里（参考的 `writer_get_para_format` 那一路函数体在盘外），
所以按证据分档它们属**我们自己想加的面**——等裁定，不自动开工。

## 6. 与本批相邻的两条边界

- 这一把筛子只查「读侧模型的字段有没有读者」，**不查**「文件里有的属性我们读没读」。
  后者是批次 #41 那份缺口清单的活，见记忆 `office-read-gap-audit`。
- 也**不查**语义对错（例如 `rot` 的单位、翻转与旋转的次序）——那由 #47 的四格判据与
  `scratch/pptxrotmut` 那 11 格钉着。
