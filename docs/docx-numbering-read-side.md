# docx 列表编号的读侧（`w:numPr` + `word/numbering.xml` → 标记与缩进）

日期：2026-11-04。批次 #43。未提交。

改动面：新增 `internal/wordproc/impl/docx_numbering.go`（629 行）、`impl/docx_numbering_test.go`（23 条行为用例）、
`impl/docx_numbering_fence_test.go`（7 条结构围栏）；
e2e 那三面之外的一面：`e2e/lib/make_docx.js`（段上的 `num` 落 `w:numPr`、新增 `numberingXml` 构建器、关系表与 theme 那条款合并）＋`e2e/lib/office_fixtures.js`（`NUM_NAME`/`NUM_DEFS`/`NUM_PARAS`/`NUM_MARKERS`）＋`e2e/verify_office_view.js` 的 U 组八格；
接线在 `impl/docx_measure.go`（取引用、叠缩进、推进计数器、报警告）与 `impl/docx_html.go`（发射 `.wp-num`）；
前端只动一枚文件：`split/app.js/08g-doc-nav.js` 里的两处豁免（大纲那一栏的文字 `:211`、查找与字数共用的那把行尺子 `:530`，见 §8）。
写侧（`spi.ParaPatch`／`CharPatch`／`styleedit`／`doc-format` 字段表）**零改动**，理由见 §10。

## 1. 这一批解决的是哪一个坏法

Word 里列表的那个号不是打出来的字：正文只写「我属于 numId=12 的第 0 级」，
号由排字引擎现算，缩进也常常由编号定义给（正文的 `w:pPr` 里可以一个缩写字节都不写）。
改之前我们的读侧没有这一路，坏法有两件，且是同一处的两件——不是两个 bug：

1. 页面上列表段落**没有号**（`1.`／`a)`／`•` 全缺），而 Word 打开同一份文件看得见；
2. 那些段落的**缩进也常常是空的**：中文模板把 `w:ind` 写在 `w:lvl/w:pPr` 上，
   我们的四层叠加缺这一层，于是列表段贴着左边缘排。

参考项目对照（`D:/dev/gencode/workspace/agent/grok/agent/doc/roe-desktop`（下称 roe-desktop））：
`grep -rn -e numPr -e numbering -e numId crates/` 计数 **0**（2026-11-04 实测，
命令与输出留在 `scratch/docxnumprobe/`）。它的编号一律交给盘外内核
（`Cargo.toml` 里的 `../../../roe/*`，那棵树不在盘上），壳里没有对应的具名读函数。
所以这一族的口径与底纹那一批（批次 42）相同：**「参考显示得出、我们此前画不出」**，
算法只能按 ECMA-376 与 MS-ONESTATE 来。把它当接口清单来抄会抄出一枚不存在的函数。

## 2. 判据的出处（四条口径，各钉一次）

规范条款（ECMA-376 Part 1）：§17.3.2.24 `w:start`（缺省 1）、§17.3.2.26 `w:numFmt`、
§17.3.2.31 `w:suff`（缺省 `tab`）、§17.3.2.16 `w:lvlText` 的 `%N` 占位、§17.3.2.7 `w:lvlRestart`。
分层（docDefaults → 命名样式链 → 编号那一级 → 段自己）出自 MS-ONESTATE 的段落属性叠加次序，
与本仓既有的四层叠加同一条轴（见 `docs/docx-theme-font-read-side.md` §分层）。

① **标记里的数字是算出来的**，不是文件里的字。文件写 `%1.`，页面要出 `3.`，
   而那个 3 来自「同一个 numId 的第几次出现」。判据必须钉到序列（`1. 2. 3.`），
   钉「画出了一枚标记」等于没钉。
② **编号那一级的 `w:pPr/w:ind` 是缩进的一层来源**，且必须叠在样式链之后、段自己之前。
   顺序换了就是坏法：叠在段之后就吃掉用户手动拖过标尺的那些段。
③ **解不出就不画**：认不出的格式、越界的层级、部件里没有的 numId、被图片/特殊字体接管的层级，
   一律留空标记，绝不补一套排字规则。补值会在页面上写出一串没人核对得出的字。
④ **「没画」与「这份文件本来就没编号」在页面上是同一张脸**，所以缺口必须进文档级警告（§9）。
   这一条是本批唯一能让用户知道「预览少画了东西」的通道。

## 3. 实测：本机三份真机文件

表由 `scratch/docxnumprobe/probe.py` 现产出（`python scratch/docxnumprobe/probe.py > scratch/docxnumprobe/out.txt`，
读 `out.txt` 即全部原始行）。文档里的数不许手改——改了就先跑探针。

| 文件 | 正文 `w:numPr` | numId → 用过的 ilvl | abstractNum | `w:num` | `w:lvl`（带 `w:ind`） | `w:suff` | `w:lvlRestart` | `w:startOverride` | lvl 上 `w:rFonts` | `w:numFmt` 分布 |
|---|---|---|---|---|---|---|---|---|---|---|
| 8种AI Agent Loop调研报告.docx | 13 | 10×3(0)、11×3(0)、12×3(0)、13×4(0) | 2 | 4 | 6（6/6） | 0 | 0 | 4（全 =1） | 0 | bullet 3／decimal 3 |
| 9x9_table.docx | **0** | —（没有引用） | 2 | **0** | 6（6/6） | 0 | 0 | 0 | 0 | bullet 3／decimal 3 |
| 颖网科技WOS多媒体系统对接协议.docx | 21 | 1×11(0,0,0,0,0,0,0,0,1,2,2)、2×4(0)、5×1(0)、6×5(0) | 6 | 6 | 54（54/54） | 0 | 0 | 0 | 10 | decimal 20／lowerLetter 17／lowerRoman 16／upperLetter 1 |

逐条形状（都在 `out.txt` 里逐枚点名）：

- **调研报告**：`abs=0` 三级全是 `fmt=bullet`、`lvlText` 为字面 `•`（U+2022，`cp=U+2022`）；
  `abs=1` 三级是 `fmt=decimal`、`lvlText` 为 `%1.`／`%2.`／`%3.`。
  `w:ind` 是 `left 720/1440/2160` 配 `hanging 360`（磅：36pt/72pt/108pt 配 18pt）。
  四枚 `w:num` 全部写 `<w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride>`。
- **9x9_table**：编号部件在包里、定义了 2 份 abstractNum，但**一枚 `w:num` 都没有、正文零引用**。
  这是模板残留的形状——读侧必须照常装载、照常不画、且不许报警（没有引用就没有缺口）。
- **协议**：`w:lvl` 54 枚**全部**带 `w:ind`；递增量按模板各不一样
  （`abs=0`：left 360 → 840 → 1260 → 1680…，hanging 360 之后是 420）——
  所以「每级半英寸」这类常量在这份文件上就会错位，缩进只能逐枚现读。
  `lvlText` 出现过全角记号：`%3．`（U+FF0E）、`%1）`、`%2）`（U+FF09）；
  `w:start` 出现过 2 与 3 与 4（`abs=2 ilvl=3 start=2`、`abs=4 ilvl=1/2 start=3`、`abs=5 ilvl=0 start=4`）；
  10 枚 `w:rFonts` 的取值是 `Times New Roman`＋`宋体` 或只写 `w:hint="default"`，**没有一枚是 Symbol／Wingdings**。
  每枚 `w:lvl` 的开标签带 `w:tplc` 属性（54/54，那是 Word 的模板 id，不参与读数）。

差分账（`impl/docx_numbering_test.go` 末尾两条）把上面这两份真文件的标记序列当 golden：
调研报告 13 枚（`•`×9 接 `1. 2. 3. 4.`）、协议 21 枚（21 枚引用全部解出）（`1. 1. 2. 3. 4. 1． 2． 2. 4) 3. 4. A. 5. 6. 1） 2） 3） 4） 5） 7. 8.`）。
golden 不是照抄本仓代码的输出：先用一份独立实现（`scratch/docxnumprobe/oracle.py`，与 Go 那一份不共用任何代码）按规范算一遍——`python scratch/docxnumprobe/oracle.py` 现在打出 13 枚（调研报告）与 21 枚（协议），与测试里那两条 `want` 逐枚相同；
再逐枚回问文件里那枚 `w:lvl` 的原始字节核对代表项（见 §11）。

## 4. 读侧的形状（函数 ↔ 行 ↔ 拦的是什么）

| 函数 | 行 | 拦／给什么 |
|---|---|---|
| `numLevelCount` | `:38` | 9 级上限（ECMA-376 的 `w:ilvl` 取值域 0–8）；越界层级不画也不补 |
| `numberingRelTail` / `numberingPartWord` | `:42` `:45` | 关系类型按**尾巴**比（命名空间年份段会变，最后一个词不会）；查不到关系才按字面路径回退 |
| `numLevel` | `:48` | 一级的定义：start／fmt／lvlText／suff／restart／para／picBullet／symbolFace |
| `numInstance` | `:80` | 一份定义的某个实例：指向哪份 abstract + 自己的 `startOverride` |
| `numbering` | `:89` | `present` 与 `declaredNums` 分开：「没有部件」与「有部件但一枚 num 都没定义」是两句话 |
| `loadNumbering` | `:114` | 任何一步落空回空表（不报错）：预览不该因为一份它不需要的部件打不开 |
| `readNumLevel` | `:192` | 逐子元素读；`rPr/w:rFonts` 的三支（ascii/hAnsi/eastAsia）任一指 Symbol／Wingdings 就记 symbolFace |
| `numberingPartName` | `:241` | 回**路径**不回字节：装载必须走唯一的 `loadPart`（它建树与索引） |
| `numWalker.step` | `:346` | 计数器（§5） |
| `startOf` | `:430` | `startOverride` 顶住 `w:start`，两者都没写按 1 |
| `renderMarker` | `:446` | `%N` 换真数字（§6） |
| `numFmtSupported` / `formatNum` | `:494` `:507` | 封闭集，表外回 `ok=false` |
| `letterNum` / `romanNum` / `ordinalSuffix` | `:545` `:568` `:585` | 三张表（裁定见 §6） |
| `styleSheet.numRefOf` | `:605` | 样式链上**最近**的一条带的 numPr，链底是 docDefaults |
| `numRefIn` | `:623` | 与正文那一路共用 `wml.NumPrOf`，免得两处各判「写没写」 |

## 5. 计数器的口径（`step`，`:346`）

1. **一趟按文档顺序**：计数器与段落同一趟推进（`docx_measure.go:283` 起、`:301` 走、`:387` 报）。
   另开一趟的话，两趟对「第 3 段属于哪个实例」只要有一处口径不同，画面上就是 `1. 2. 4.`。
2. **键是 numId 实例**，不是 abstractNumId：同一份定义的第二个实例重新从起点数
   （调研报告那四枚 `startOverride=1` 就是给每个实例归零的写法）。
3. **三档**（`:378`）：这个实例第一次出现、或比上一段更深 → 落起点**不加一号**
   （Word 的可观察形状是 `1.` → `a.` → `b.`：进子表那一步不会把父级顶高）；
   同级或更浅 → `++`；但这一档若计数为 0（只可能是上面那道 `w:lvlRestart` 刚清掉的）→ 落回起点。
4. **深级清零**（`:406`）：回到浅级时所有更深的级作废。
5. **父级补起点**（`:384`）：`lvlText` 常写 `%1.%2`，父级从没数过也要有值，否则渲染不出。
6. `w:lvlRestart`（`:371`）先清再数，所以本级自己也能被自己的 restart 清掉。
   本机三份真文件里这一枚计数 **0**（§3 实测），所以第 3 档与第 6 条只有规范可依：
   取值按 MS-ONESTATE 的字面语义（清掉＝下一次回起点），不挑「起点为 1 时两边相同」那一侧蒙过去。

## 6. 标记格式的封闭集与本仓裁定

认得并渲染的 `w:numFmt`：`decimal`／`decimalZero`／`lowerLetter`／`upperLetter`／
`lowerRoman`／`upperRoman`／`ordinal`，另加两枚走旁路的——`bullet`（`lvlText` 逐字出字符）
与 `none`（解出来了、答案是没有标记）。表外（`chineseCounting` 一族、`ordinalText`、天城文、
来文、泰文…）一律不画 + 文档级警告点名其字面值。

四条裁定（本仓定死，判据只能钉在函数上，别处不许再算一套）：

1. **字母过 26 用双射 26 进制**：`a…z`，27→`aa`，52→`az`，53→`ba`，702→`zz`（`:545`）。
   ECMA-376 没定义 26 之后的进位，Word 的实际形状就是这一族。
2. **罗马数字封顶 3999**：4000 以上回空串 → 不画标记（`:568`）。
   Word 靠带上横线表示千倍，CSS 与这份读数都表达不了；宁可不画也不编一串没人核过的记号。
3. **`w:lvlRestart` 清掉后落回 `w:start`**（不是 `start+1`，也不是无条件 `++`）。
   钉它要用 `w:start≠1` 的夹具（起点为 1 时 0+1 恰好等于起点，判据看不见这一档）。
4. **`%N` 取「那一级自己的」格式**，不是本级格式（`:446`）：`%1.%2.%3.%4.` 在三级上渲染成
   `2.c.i.1.` 而不是 `2.2.2.2.`。`%N` 指的是**同一份 abstractNum 里**的第 N 级（N 从 1 起，ilvl 从 0 起）。
5. **`w:suff` 缺省 `tab`**（ECMA-376 §17.3.2.31 的 defaultValue，非替文件编值）。
   本机三份真文件一处都没写 suff，所以三档形状（`tab`／`space`／`nothing`）只有夹具可依。

## 7. 缩进：四层叠加里的那一层

`docx_measure.go:305-309`：先取 `base`（docDefaults → 命名样式链），
`mk.lvl` 为真才叠编号那一级的 `w:pPr`，最后叠该段自己的直接格式。

- `mk.lvl` 与 `mk.on` 是分开的两枚：`fmt=none`、图片标记、格式认不出这三种**照样带缩进**，
  因为 Word 里那些段照样缩进去，只是没有号。把它们混成一枚就会连缩进一起丢。
- 引用的来路两层各找一次（`:295` 段自己、`:297` 样式链）：段自己写的 `w:numPr` 优先，没写才问样式链——
  中文模板的「列表段落」样式把 numPr 全住在样式里，正文一个字不写。

## 8. 出口：纸面上的那一格

`docx_html.go:583` 把 `numMarkerHTML`（`:638`）排在正文之前、空段的 `&#160;` 之后。四种形状（`:619` 的注释就是判据）：

| 条件 | 画出来 |
|---|---|
| `suff=tab` 且有悬挂量 | `<span class="wp-num" style="display:inline-block;width:18pt">1.</span>` |
| `suff=space` | `<span class="wp-num" style="white-space:pre">1. </span>`（一枚真空格） |
| `suff=nothing`，或 tab 而无悬挂 | `<span class="wp-num">1.</span>` |
| `NumMarker` 为空 | 什么都不发射 |

- 盒子宽度取该段读数的**悬挂量**：`IndentFirstChars≠0` 用 `em`，否则用 `IndentFirstPt` 的 `pt`
  （与 `indentCSS` 同一条取舍，两处不许各判一套）。宽度是文件里写的数，不需要字体度量——
  这与 `.wp-tab` 那一族「最后一公里在浏览器里算」正相反。
- `tab` 而没有悬挂量时**不补盒子**：那时制表落到哪由制表位表决定，而这一行没有位可落，
  硬造一个宽度就是替文件编一个它没写的数。
- 类名 `.wp-num` 是前端两处豁免的标记（`08g-doc-nav.js:211` 大纲那一栏的文字、
  `:530` 那把「查找与字数共用」的行尺子：`fmFindLines` 走的就是 `fmFindTextNodes`，
  所以一处阻住两把尺子。
  与 `.wp-hf`、`.wp-tab` 同族：它不是正文写的字。样式全写在 inline——
  全局 CSS 里那几枚 `.wp-` 选择子（`20-doc-layout.css` 的 `.wp-doc`/`.wp-sec`/`.wp-hf`）只管「纸的身份与外框」，
  一处排版样式都不写，而 `.wp-num` 在**任何一片** CSS 里都不出现（围栏逐片扫过）。

## 9. 警告：五句话，各是一次缺口

`numWalker.warn`（`:320`）在文档级各报一条（不许多报：警告指不到具体某一段）：

1. 正文有 `w:numPr` 而这份文档没有编号部件（带引用枚数）；
2. 正文引用了部件里没定义的 `w:numId`（逐枚点名）；
3. 认不出的 `w:numFmt`（点名字面值，并说出支持集）；
4. 用图片当标记的层级（`w:numPicBulletId`）不参与，只画缩进；
5. bullet 层的 `w:rFonts` 指向 Symbol／Wingdings 时，那套**字形**不参与（同一枚码位在那两种字体里是另一个图形）。

`w:numId="0"` **不报警**：那是文件明说「这一段不要编号」，不是缺口（`:348`）。

## 10. 刻意不进写侧（本批唯一的界线）

`spi.ParaPatch`／`CharPatch` 里没有编号那一位，`styleedit` 不写 `w:numPr`，
`doc-format` 的字段表没有编号键，前端也没有「加编号」的钮。加进去就是假旋钮：
本批只解出「文件写了什么」，还没做「怎么把它写回去」——真接写侧要同批改
`styleedit` 的 `w:numPr`/`numbering.xml` 写入、字段表与那一排钮，那是契约面，等裁定。
这条界线与批次 42 的底纹是同一条理由，由围栏钉住（§11）。

## 11. 五面尺子的分工

| 尺子 | 位置 | 钉什么 | 账面 |
|---|---|---|---|
| 行为单测 | `impl/docx_numbering_test.go` | 计数序列、格式表、三档 suff、四层缩进、样式链/docDefaults 来路、表内表外、五族警告、部件按关系找、页眉页脚那一.story 共用正文的编号表、以及**两份真文件的 golden** | 23 条，全 PASS（`go test ./internal/wordproc/impl/ -count=1`） |
| 结构围栏 | `impl/docx_numbering_fence_test.go` | 写侧模型没有编号那一位（同一条测读数侧必须有两枚）、`styleedit` 整目录零 `numPr`、发射一处＋四档各一枚＋不许写死盒子宽度、计数器与段落同趟（行号次序）、缩进叠加次序、`numFmtSupported` 的键集合逐枚点名、警告五句一条不多一条不少、`.wp-num` 类名与前端两处豁免同一串且不进任何一片 CSS | 7 条，全 PASS |
| 变异台账（Go） | `scratch/docxnummut/run_all.py`（23 格） | 每格改一处产品码、跑整包、按 sha256 还原——「这一格的判据真会红」的自证 | 21 抓＋2 对照（两条等价体如实留着），基线 156 条 PASS、COMPILE 0 |
| 变异台账（前端） | `scratch/docxnummut/js_run.py`（J01/J02 两格，每格重构建一份 exe） | 08g 那两处 `.wp-num` 豁免各被哪一格钉住（后端零改动，只有浏览器看得见） | 2 抓，基线 `PASS=146 FAIL=0` |
| 真浏览器 e2e | `e2e/verify_office_view.js` 的 U 组八格（U1~U8）＋夹具那一份（`e2e/lib/make_docx.js` 的 `numberingXml` 与段上的 `num`、`e2e/lib/office_fixtures.js` 的 `NUM_*`） | 屏幕上的形状：标记的枚数与序列、计算样式里的 `margin-left`／`text-indent` 真的按当级 `w:ind` 落地、`w:suff` 四档各自的形状、`numId=0` 与没挂 `numPr` 那两段什么都不画、标记**不吃进字数**、大纲那一栏不带标记 | 八条全 PASS，整本 `RESULT: PASS=146 FAIL=0`（`bash e2e/run_office_view.sh`） |

golden 的可信度：真文件序列先由一份**独立实现**（`scratch/docxnumprobe/oracle.py`，纯 python）
按规范算一遍，再用本仓代码跑一遍，两侧相同才登记；此外手工回问了三个代表项的原始字节
（`numId=5` → `abs=5 ilvl=0` 的 `<w:start w:val="4"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1)"/>` ⇒ `4)`；
`abs=2 ilvl=2` 的 `start=1`＋`%3．` ⇒ 首枚 `1．`；`numId=1` 的 `ilvl=1` ⇒ `abs=2` 那级 `upperLetter`＋`%2.` ⇒ `A.`）。
只信任一侧都会把「同一处理解错」洗成「实现正确」。

U 组八格各钉一族只有浏览器看得见的坏法（夹具：`office_numbering.docx`，十三条段、十一枚标记，四档 `w:suff`、三条 `w:ind` 层级、一枚 `startOverride`、两段反向对照）：

- U1 段数与标记枚数先对上（位置类判据的退化守卫：夹具塌了下面每一格都会「什么都不比」而全绿）；
- U2 纸面 `.wp-num` 的 textContent 按文档顺序逐枚＝`NUM_MARKERS`（期望值来自 oracle，见 §3，不在 e2e 里复述）；坏法＝读数算出了号而 HTML 侧接错了位置，Go 的字符串判据照旧全绿而屏幕一片空白；
- U3 `getComputedStyle` 的 `margin-left`/`text-indent` 逐枚由当级 `w:ind` 现推（twips→px 只有 96/1440），皮里一条 `!important` 就红；
- U4 `numId=0` 与没挂 `numPr` 那两段：无标记、正文一字不少；
- U5 `w:num` 那层的 `w:startOverride` 单独点名（只比整串的 U2 会红而说不出凶手）；
- U6 `w:suff` 四档各按其形状：`tab`＋悬挂是定宽 `inline-block`（宽度＝文件里的 hanging，不是量出来的）、`space` 尾部一颗空格且不定宽、`nothing` 无 style、`tab` 而无 `w:ind` 那枚**不许长盒子**；
- U7 状态栏字数＝十三条正文现算的数，十一枚标记一字没吃进去（与 `.wp-hf`/`.wp-tab` 同一条豁免）；
- U8 大纲那两行的文字是正文而不是「1. 正文」（否则大纲与查找两把尺子各说一套）。

变异台账第一次跑用的是 `go test ... -run TestNumbering` 那把窄过滤器，把四格误记成存活（N04／N12／N17／N20）。改成**整包跑**之后：N20 立刻被一条包外的通用用例（`TestRenderHTMLParagraphCSS`）抓到——窄过滤器会把「别人早抓到了」写成缺陷，而这一批的产品码改在 `docx_html.go` 与 `docx_measure.go` 的**公用**出口上，钉住它们的用例不一定叫 TestNumbering*。N12 与 N21 是两条等价体，如实留着：前者的 `paraStyle != ""` 恒真（段没写 `w:pStyle` 也落到 `normalID`，而它出厂就是 `Normal`，见 `docx_styles.go:114`、`:194`），后者的 `w:start` 取值域里没有负数。

剩下 N04／N17 两格是真缺口，各补一条判据：

- **N04**（回到浅级时只作废隔一级）：`numBodyMain` 走过 2 级就直奔 3 级、从不回到 2 级，而「更深一级 ⇒ 取起点」那条规则恰好把残留的计数盖掉——只有**标记自己引用了那一级**时两侧才分得开（Word 的多级列表正是这个形状，第 3 级写 `%2.%3.`）。新夹具 `numDefDeeperRef`（第 2 级 `w:start=5`：起点是 1 时旧计数与重新起点算出同一个字符，这一格就白写）与 `TestNumberingDeeperLevelsVoidOnStep`，走 0→1→1→0→2，期望最后一枚是 `e.1.` 而不是 `f.1.`。
- **N17**（磅那一套的悬挂取不到负值）：Go 侧从来没有一条用例断过 `width:18pt` 那枚盒子，而本机三份真文件的每一级都是纯 twips 的 `w:left`＋`w:hanging`、一枚 `w:*Chars` 都没有，走的正是这条分支；此前只有屏幕上的 U6 量过它的计算值。补 `TestNumberingHangingPtBox`：先 `t.Fatalf` 自证夹具（chars=0／pt=-18），再断 HTML 上那一串。

前端那一半另开一本 `scratch/docxnummut/js_run.py`（J01/J02 两格）。上面 Go 那 23 格量的是「读数算得对、HTML 排得对」，而 **08g 那两处豁免被拿掉之后后端一个字没变**——页面会把「1. 」数进字数、把大纲写成「1. 甲」。这类坏法只有重新 `go build` 出一份带变异前端的 exe 才现形，所以每一格都各自构建一次（落 `tmp/server_nummut.exe`，仓库根那枚是用户正在跑的，绝不覆盖）。账面：**基线 `PASS=146 FAIL=0`，J01 只把 U7 弄红、J02 只把 U8 弄红（各 `PASS=145 FAIL=1`）**——两格各自钉一条、互不串味，这正好反证 U7 与 U8 不是同一条判据的两遍。

两个工具坑（都在这一本上踩到，写下来是因为它会伪装成「套件在空转」）：

- python 的 `subprocess` 里写 `['bash', ...]` 会解析到 **WSL 那一份**，它这里没有 `/bin/bash` ⇒ 输出一行 wsl 报错、退出码非 0、`RESULT:` 那一串从来没出现过（「没抓到」与「根本没跑」同形）。编排 shell 一律给 Git Bash 的全路径。
- 给 python 的字符串常量写 Windows 路径时，反斜杠串会被吞：`\bin\bash.exe` 里两处 `\b` 各变成一枚退格（0x08），路径就成了 `Git<BS>in<BS>ash.exe`（`FileNotFoundError`，而报错文本里那两枚不可见字符看不见）。⇒ 路径常量一律用正斜杠。

夹具的复算两步（第一段落包、第二段现量 golden）：
`node scratch/docxnum_e2e/dump.js` 与 `python scratch/docxnumprobe/oracle.py "<那份 docx 的绝对路径>"`——后者新增的单文件模式打印 `paras/refs/markers/want/align` 与两串序列，`align=OK` 才算这十一枚可与 `NUM_MARKERS` 对齐。

## 12. 已知未修（等裁定）

1. **编号的写侧**（§10）。
2. **图片项目符号**（`w:numPicBulletId`）画不出来：那一枚是包里的另一张图片部件，本批只点名。
3. **Symbol／Wingdings 的字形**：码位对、图形不对（§9 第 5 条）。本机三份真文件无样本，
   所以这是「表外形状」而不是「已知的错位」。要真修得引字形表或截图，属于版式承诺。
4. **`w:lvlText` 里的字体相关变体**（如 `%` 后跟空格、`lvlText` 为空串）按字面出字符，未做二次加工。
5. **模板读取节点的 numPr 丢弃**：`impl/docx_template.go` 的样式抽取会把样式级的 `w:numPr`
   落在模板外（本批只补了正文读取那一路）。要不要连模板一起接，等裁定。
