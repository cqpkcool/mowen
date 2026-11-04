# docx 主题字体读数（`w:rFonts` 的 `*Theme` 记号 → `theme1.xml` 那两枚面）

批次：办公窗 docx 一族第 40 批。落地面只有**读侧**：预览与回显会把主题记号解成真字体名，写侧一个字都不解。
参考项目的实现是被移植那份 Rust（wordcraft），本仓不重述 ECMA 的记号清单——凡规范里我没逐个验证的，
这里也逐个不点名。

## 1. 这一批解决的是哪一个坏法

Word 写文档默认字体时几乎不写字面名，写的是一枚**主题引用**：

```xml
<w:rPr><w:rFonts w:asciiTheme="minorHAnsi" w:hAnsiTheme="minorHAnsi" …/></w:rPr>
```

真面目住在同一包里的 `word/theme/theme1.xml`，取 `a:themeElements/a:fontScheme` 的
`a:majorFont|a:minorFont → a:latin@typeface`。落地前本仓只认字面名，症状是**中文模板的正文在预览里
一律落回浏览器的缺省面，而 Word 打开是等线**——同一份文件两种样子，就是「预览与 Word 不同判」这一族最难查的形状
（原话写在 `impl/docx_measure.go` 那句「仍不参与的四层」聚合警告里，这一批把它改成了真话）。

## 2. 判据的出处（逐条对照，不靠规范推）

| 本仓那一格 | 源 |
| --- | --- |
| 记号只看 `major` / `minor` **前缀**，后缀一概不看 | `crates/docx/src/read/props.rs:84-87` 的 `theme_font`（`t.starts_with("major")`） |
| 西文那一支的取层链：`asciiTheme → ascii → hAnsiTheme → hAnsi → 按 w:hint 顶替` | `props.rs:145-165` |
| `fontScheme` 只取 `a:latin` 那一支 | `crates/docx/src/read/mod.rs:674-682` |
| 中日韩那一支**留给继承**，本仓同样不接 | `props.rs:168-170` 的注释 |

「只认前缀」这一条是有代价的取舍：`majorHAnsi`／`majorEastAsia`／`majorBidi` 在 OOXML 里是三枚不同记号，
而一份主题的 latin 只有一枚。把记号名单写进判据就等于把「Word 认哪些」变成我的猜测，所以判据也只判前缀
（`TestThemeTokenReadsOnlyThePrefix` 钉这一条，B1 那格变异当场红）。

## 3. 读侧的形状（新文件 `impl/docx_theme.go`，110 行）

- `themeFaces{major,minor}` + `latinOf(token)`：空记号回空串（＝这一层没给值，调用方的链自然往下走）；
  非空只看 `strings.HasPrefix(token,"major")`（`docx_theme.go:55-63`）。
- `readThemeFaces(a,docPart)`：只取两枚 `a:latin@typeface`，`TrimSpace` 后装进 `themeFaces`（`:71-84`）。
  任何一步落空回**零值**——那时 `latinOf` 恒回空串，读侧行为与这一族落地前逐字相同，这是这一处的安全网。
- `themePartBytes(a,docPart)`（`:90-110`）两条定位路，次序是「先按关系、后按目录」：
  ① 按 `word/_rels/document.xml.rels` 找类型尾巴为 `/relationships/theme` 的那一条
  （`ooxml.RelPart("word", target)`：`Target="../theme/global.xml"` → `theme/global.xml`）；
  ② 关系表查不到再按 `word/theme/` 前缀扫包——给**手改过的**或别的生成器写的文件兜底
  （那种文件部件明摆在包里而关系条目没写）。
  两条都要有夹具：只有 ① 时 ② 是没被走过的代码；只有 ② 时 ① 成了「可省的一半」
  （`TestThemeReachedOnlyThroughRelationship` 专门把部件放到包根的 `theme/global.xml`，让扫包那条前缀注定看不见它）。
  另外 `TargetMode="External"` 的关系**不当包内部件用**（`:94` 那一筛）：OPC 里 External 的目标是给人点的地址，
  不是 part 名；同一格还留着那条负向夹具。

## 4. 装填时机：早退之前，一层一次

`readStyleSheet`（`impl/docx_styles.go:99-105`）在**三条早退之前**就把 `ss.theme` 装好：样式表缺失的文档照样可能有主题，
而正文的直接格式里那枚 `w:asciiTheme` 必须解得开——早退时才没解，就是「同一枚记号在有没有 styles.xml 的两种文件里
给出两种字体」那种分叉（C5 那格变异把它挪到第一条早退之后，当场红）。

主题参与的是**三层各解一次**，用带主题的入口 `wml.ReadCharPrTheme(raw, rPr, ss.theme.latinOf)`：

| 层 | 位置 |
| --- | --- |
| docDefaults（文档默认值） | `impl/docx_styles.go:124` |
| 命名样式（`w:style/w:rPr`，含标题那一路） | `impl/docx_styles.go:168` |
| 段末标记自己的 `w:pPr/w:rPr` | `impl/docx_measure.go:303` |
| 每个 run 自己的 `w:rPr` | `impl/docx_measure.go:331` |

只钉 docDefaults 时「命名样式那一层没接」照旧全绿，而那种坏法在屏幕上就是「标题跟正文一个字体」——
所以 `TestThemeRefResolvesThroughBothLayers` 两层各断言一次。

中日韩那一支仍只认字面 `w:eastAsia`（`wml/props.go` 的 `ReadCharPrTheme`）。这是**实测**决定的，不是偷懒：
本机那份带 theme part 的真中文文档里，major/minor 两枚都是 `<a:ea typeface=""/>`（空串），
中文面孔住在 `a:font script="Hans"` 那 94 条逐字种清单里，选哪一条要看这个 run 的语种——语种不参与本仓的读数。
夹具照真机形状写（`<a:ea typeface=""/>` 留空），而不是照规范造一份「ea 也有名字」的理想文件。

`w:hint` 那一支照搬了：只写 `w:eastAsia` + `w:hint="eastAsia"` 的中文模板 Normal 常常一个字面西文名都不给，
丢掉这一支会把「这格其实指了宋体」读成「什么都没指」，整页落回浏览器缺省面（A3/A4 两格变异各钉一条边）。

## 5. 写侧的边界：合并底一个字都不解主题

写侧的合并底用**不解主题**的 `wml.ReadCharPr`：`impl/docx_format.go:103`、`styleedit/editor.go:147`（planDefaults）、
`styleedit/editor.go:374`。三个入口的分工写在 `wml/props.go` 的两条注释上（`ReadCharPr`:215 与 `ReadCharPrTheme`:229）。

为什么（这一条是台账跑出来的，第一版注释写错了口径）：`wml.CharSlots`（`wml/emit.go:88-102`）只在
`patch.Font != nil || patch.FontEastAsia != nil` 时才发射 `w:rFonts`，而发射的是 **merged 的全量**。所以：

- **只加粗**这类补丁压根不碰 `w:rFonts` → 合并底被污染在这一条路上是**行为无感**的；
- **只改中日韩那一支**（页面上「中文字体」那一格）→ `merged.Font` 一旦带着解出来的面名，
  同一枚 `w:rFonts` 会把 `w:ascii`/`w:hAnsi` 一起钉进这一格，从此这份文件改了主题也不跟着走。

也就是说：物化的触发条件是「patch 点到字体那一族」，不是「任何一次写入」。
`TestWriteSideDoesNotMaterializeThemeFont` 因此分两腿：甲腿（只加粗）钉的是「写入顺手改了别的格子」，
乙腿（只改中日韩）才是主题闸——把甲腿当成主题闸会以为这一族有覆盖，而它没有（A2/D1 两格第一轮就是这么存活的）。

## 6. 出口：读数怎么走到用户眼前

- `GET /:id/files/doc-layout` 的 `data.defaults.font`（`internal/web/handler/doc_preview.go` 的 `appendDefaults`，
  键名逐字照抄写侧 `wordCharFields`，只 Put 非空 ⇒ 键缺席＝文件没说）。
- 办公窗「设计」页那一框 `input[data-of-def="font"]`（分片 `15g-office-docx-design-review.js`）：
  构造当场由 `FmtState.defaults.font` 填值，tooltip 说的是**两支持**——
  「写的若是 `@w:asciiTheme`/`@w:hAnsiTheme` 主题记号，这里显示按 theme1.xml 解出来的面名」。
- 纸面：`runHTML` 的 `font-family` 走的就是链上叠完的那一份，所以「读对了却没画」这一族由 T1/T2 直接量 DOM 上的 style 钉住。

## 7. 三条尺子的分工与账面

| 尺子 | 位置 | 钉什么 | 本轮账面 |
| --- | --- | --- | --- |
| 主题单测 9 格 | `impl/docx_theme_test.go` | 两层各解一次／前缀／记号压字面／关系与回退两条路／EA 与 hint 的边界／写侧不物化 | 9/9 PASS |
| 源码形状围栏 1 格 | `impl/docx_charpr_fence_test.go` | ①发射器∩解主题=空 ②用不解主题入口的必须是发射器 ③每处 `ReadCharPrTheme` 第三实参不许是 nil | PASS |
| 浏览器 e2e T 组 5 格 | `e2e/verify_office_view.js`（夹具 `office_theme.docx`，`e2e/lib/make_docx.js` 的 `opts.theme`） | T1 标题面／T2 正文面／T3 读数／T4 那一框／T5 反向对照（没主题就不许编） | PASS=131 FAIL=0（RC=0） |

围栏为什么必须存在（而不是「有九条行为用例就够了」）：行为用例只能钉**当下接了的那几处**。
把面名喂进写侧合并底这一族在「只加粗」路上行为无感（见 §5），读数侧漏接一处又是两种夹具各自都能全绿——
两头各自的坏法不同，①②③ 这三条集合关系是唯一能同时看住的形状。围栏与单测**同包**，
所以台账按两套显式 `-run` 名单分族（不能用 `TestTheme` 前缀：围栏那格也叫 TestTheme*）。

复跑顺序（缺一都会得出可信的假结论）：

```sh
cd src && go test ./internal/wordproc/... -count=1                    # 两本靶子 + 全包
python scratch/docxthememut/run_all.py --dry                          # 24 格锚点各命中 1 次
python scratch/docxthememut/run_all.py                                # 基线全绿后逐格跑，写 ledger.md
cd src && go build -o ../scratch/e2e-server-theme.exe ./cmd/server    # go:embed 的前端在二进制里
cd e2e && MOWEN_E2E_BIN="D:/…/scratch/e2e-server-theme.exe" bash run_office_view.sh
```

台账 `scratch/docxthememut/`：**24 格 = 18 抓 + 2 条阴性对照（只动注释）+ 1 条等价体 + 3 条「尺子边界」**。
- 等价体 C4：`impl/docx_measure.go:303` 那份 `markOwn` 的主题实参**不承重**——它只被 `MarkSizePt` 消费
  （字号与字体两回事），递 nil 行为逐字不变，抓不住是应该的；同一处改动交给围栏就是 C4b，③ 当场抓住。
  「行为看不见的那一半由结构守住」在这一格上是实证的，不是口号。
- 尺子边界 E3/E4/E5：分别削弱围栏的 ③／②／非空闸**本身**。文本围栏没有自己的读者，改它自己全场照绿——
  记的是尺子量到哪儿，不是漏掉的坏法。

## 8. 已知未修（等裁定，两条都在写侧）

1. **改中日韩那一支会把该 run 的 `w:asciiTheme` 整枚抹掉**：`CharSlots` 用 merged 全量重建 `w:rFonts`，
   而写侧模型里根本没有主题那四枚记号（`spi.CharPatch` 只有 `Font`/`FontEastAsia`）。
   这条在**正确代码**下也发生（乙腿的夹具实测：写完只剩 `w:eastAsia`）。后果是那格的西文从「跟着主题走」
   变成「回落链」——多数文档里两者同一枚面名，所以观感常常没变，但改主题名就不再跟着变。
   修它要动契约面（`spi.CharPatch` 加字段 + `CharSlots` 发射 + `CharPatchProblems` 取值域 + 前端字段），
   不属于「读数」这一批，所以留手。
2. **主题记号在场的文件里，「设计」页填一枚字面默认西文字体不会改变观感**：链上 `asciiTheme` 排在 `ascii` 之前，
   Word 也如此——这是写侧语义（§4 那条取层链的必然结果），页面文案没说反话，但用户会觉得那格「按不动」。
