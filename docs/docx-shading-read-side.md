# docx 底纹读数三处（`w:shd@fill` → 段／run／表格格的纸面实色）

日期：2026-11-03。批次 #42。未提交。改动只在 `internal/wordproc` 的四枚文件里，前端零改动。

## 1. 这一批解决的是哪一个坏法

Word 里给一段（或一格、一串字）铺一层底纹色，是「开始 → 底纹」那枚按钮，颜色任意。
改之前我们的读侧只认具名突出色（`w:highlight`，Word 那 16 色），任意色底纹**整族读不出来**：
中文模板里那层灰底表头、浅黄底的提示段，预览的纸上全是白的，而 Word 的截图里有。

参考项目对照（`D:\dev\gencode\workspace\agent\grok\agent\doc\roe-desktop`）：
`crates/slint-shell/src/ribbon/writer_home.rs:275-313`（`set_shade`）、
`crates/doc-core/src/session.rs:2783`（`writer_set_para_shading`）、`:2914`（`writer_set_color "bg"`）。
注意这三处是往**盘外内核**（`../../../roe/*`，那棵树不在盘上）写的命令，壳里没有对应的具名读函数，
底纹只出现在 `render_writer_viewport` 的位图里。所以这一族的口径是「参考显示得出、我们此前画不出」，
不是照抄它的一枚读接口——把它当接口清单来抄会抄出一枚不存在的函数。

## 2. 判据的出处（三条口径，各钉一次）

规范：ECMA-376 §17.3.2.28 `CT_Shd` 有三枚属性——`w:val` 图案名、`w:color` 线色、`w:fill` 底色。

① **读对了还要上纸**。同一处改动跑两条出口（`Measure` 的读数 + `RenderHTML` 的纸面 DOM）才算数：
   只量读数的话，「读进了 Layout 却没发射」这一族坏法全绿。
② **图案档不许冒充实色**。Word 写实色时是 `val="clear"` + `fill=色号`；写 `pct25`／`diagStripe`
   那类图案时画的是筛着那层色的点子。CSS 的 `background-color` 只能表达实心，所以 `val` 不是
   `clear`／空的一律不画。这一条必须有用例钉着，否则「把 `val` 一并忽略」的改动会把图案画成
   一整块实心——看着像更准了，实际是替作者改了版式。
③ **与具名突出色的先后**。Word 画的是底纹**盖在**突出色上；CSS 里同名属性后写的赢，
   所以发射顺序就是语义。判据钉的是次序，不是「两枚都在」。

## 3. 读侧的形状

`internal/wordproc/wml/props.go:301 ShadeFill(raw, parent) string` —— 三位闸，读不出一句实话就回空串：

| 闸 | 行 | 拦的是什么 |
|---|---|---|
| `val` 非空且不等于 `clear`（大小写不敏感） | `:306` | 图案档整族（口径 ②） |
| `len(fill) != 6 \|\| !isHex6(fill)` | `:310` | `auto`、坏串，以及**样式表注入**——这一串要直接落进 `style` 属性，文档内容不许变成任意一段 CSS |
| 归一 `ToUpper` | `:313` | 纸面与判据只认一种写法 |

`isHex6`（`:317`）是恰好六位的那把尺，不用 `regexp` 是因为这一族在热路径上（逐段逐 run 各调一次）。
`w:fill="auto"`（按文字色自动配底）不参与：那是 Word 自己的算法，我们算不出同一枚色。

## 4. 三处落点（层 ↔ 调用点 ↔ 发射点）

| 层 | 读数落点 | 纸面发射 |
|---|---|---|
| 段落 `w:pPr/w:shd` | `impl/docx_measure.go:294` | `impl/docx_html.go:539`（`s.add("background-color", hex)`） |
| 字符 `w:rPr/w:shd` | `impl/docx_measure.go:336` | `impl/docx_html.go:715`（排在 `spi.HighlightRGB` 那一条**之后**） |
| 表格格 `w:tcPr/w:shd` | `impl/docx_objects.go:299` | `impl/docx_html.go:383`（`cs.add(...)`，td 的样式串） |

三处发射都过同一把尺 `cssHexColor`（`docx_html.go:452`：恰好六位且 `spi.IsColorVal` 才落 `#RRGGBB`）。
读侧与发射侧各判一次「什么算合法色号」一定会分叉，所以两处共用一枚函数——这条不是风格问题，
是分叉的坏法有过先例（边框那族与颜色那族本来各判一次 `auto`）。

## 5. 刻意不进写侧（这是本批唯一一条界线）

`spi.CharPatch` / `spi.ParaPatch` 里**没有** `Shade`。加进去就是假旋钮：
那两个结构同时是「写侧字段表」和「样式链的继承载体」（`ReadParaPr` 返回 `spi.ParaPatch`，
`OverlayPara` 把它逐层叠起来），只给读数加一位而发射器发不出，页面上就会长出一枚
「点了没反应」的钮——本仓最忌讳的形状。真要接写侧，得同时改 `styleedit` 的 `w:shd` 写入、
`doc-format` 的字段表与前端那一排钮，那是契约面，等裁定。

这条界线由围栏钉住（`impl/docx_shade_fence_test.go:39 TestShadeNotInTheWritePatchModel`），
并且带反向对照：同一条测试要求 `CharLayout`／`ParaLayout`／`TableCell` 三枚读数**必须**有 `Shade`，
否则「写侧没有」那句判据是空话。

## 6. 样式链那一层不参与（已知边界）

`ShadeFill` 拿的是段自己写的 `pPr`（`docx_measure.go:282`）与 run 自己写的 `rPr`（`:330`）。
`w:docDefaults` 或命名样式上写的 `w:shd` 读不到——中文模板里确实有这种写法（标题样式自带底纹）。
要接这一层，`spi.ParaPatch`/`CharPatch` 得加一位**指针**型的 `Shade`（`Overlay` 的继承语义靠 nil），
连带 §5 那条界线一起动，所以留手待裁，不在这一批里顺手改。

## 7. 出口：读数怎么走到用户眼前

`GET /api/ai/workers/:id/files/doc-layout` → 那份 HTML 由 `08e-doc-layout.js:243` 用 `innerHTML`
挂进 `#ofPaper` → 办公窗的纸面。整条链上只有 wordproc 一处碰底纹，前端零改动。

## 8. 三条尺子的分工与账面

| 尺子 | 位置 | 钉什么 | 账面 |
|---|---|---|---|
| 行为单测 | `impl/docx_shade_test.go`（199 行） | 三处各读各画、图案档不画、坏值不进、次序、**改写回路** | 7 条，全 PASS |
| 结构围栏 | `impl/docx_shade_fence_test.go`（135 行） | 写侧没这一位、三处调用点一枚不少、发射三处与次序、两条闸没被放宽 | 3 条，全 PASS |
| 真浏览器 e2e | `e2e/verify_office_view.js` 的 S 组 + `e2e/lib/make_docx.js` 的 `shdXml`/`tableXml` | 计算样式里那枚底色真的生效（只看 HTML 子串分不清「没发射」与「发射了被皮盖住」） | S1~S7 共 7 条；整本 `PASS=138 FAIL=0` |

e2e 那一本的跑法（`tmp/server_shade.exe` 是本批构建物，仓库根那份是用户正在跑的，不许覆盖）：

```
cd src && go build -o ../tmp/server_shade.exe ./cmd/server
MOWEN_E2E_BIN='D:\dev\gencode\workspace\agent\grok\mowen-go-v\tmp\server_shade.exe' bash e2e/run_office_view.sh
```

量到的三枚计算值（现读，不是回填）：段 `rgb(255,242,204)`、run `rgb(226,239,218)`、
格 `rgb(217,225,242)`；没写底纹的那一格、图案档、`auto` 三处都是 `rgba(0,0,0,0)`。

夹具另起一枚 `office_shade.docx`（`e2e/lib/office_fixtures.js:SHADE_NAME`）而不往共用那份里加：
共用那份被 A/B/C/D/H/G/N/T 八组读着，加一条 `w:shd` 就等于给那八组各添一次「底色从哪来」的变量。
`make_docx.js` 这一批新增三项能力：段／run／格的 `shade`、`shadeVal`（图案名，反向靶子）、
以及 `rows` 造的 `w:tbl`——表头那一格的底纹住在 `w:tcPr` 上，段与 run 那两层夹具走不到这一层。

变异台账：`scratch/dockshademut/run_all.py`，17 格 → **14 KILLED、3 SURVIVED**
（D2 与 D4 是两条尺子边界，见下；N1 是阴性对照，只动注释）。账面由脚本自己的 `CELLS` 落
`ledger.md`，不手抄。跑前基线全绿（`BASELINE_GREEN`），每格跑完按 sha256 还原复核。
两条尺子边界记在这里，免得下一轮把它们当漏网：

- **D2**（删掉围栏里那条 `w:val` 检查）存活：行为用例 A1/A2 已经判到同一条，删这一句放不掉任何产品坏法。
- **D4**（从围栏的正对照清单里删掉 `spi.TableCell` 那一行）存活：正对照是一张清单，
  删一行就静默少覆盖一格。这一族产品坏法仍由 B3／C2（调用点与发射点）抓住，所以没有漏网，
  但**这条尺子的形状要知道**：清单型正对照不防「清单被缩短」。
- **A5**（`ToUpper` 改成 `ToLower`）被抓，但抓到它的是字面 needle 判据——纸面颜色对浏览器等价，
  所以那一格标的是尺子边界（`ruler`），不是产品坏。

e2e 那一条抓不到的东西也写清楚：`office_shade.docx` 里那一枚表只用来量底色，
表格的列宽、跨页、合并格这些版式事实不在本批范围。

## 9. 已知未修（等裁定）

1. §6 的样式链底纹（要动 `spi` 的补丁模型 ⇒ 契约面）。
2. 底纹的写侧按钮（同一处契约面，且必须与 `styleedit` 的 `w:shd` 写入同批落，不许先长钮）。
3. 图案档（`pct25`／`diagStripe` 那一族）真画出来：CSS 得用 `background-image` 造点阵，
   那是版式承诺而不是读数承诺，本批只做「不冒充实色」。
