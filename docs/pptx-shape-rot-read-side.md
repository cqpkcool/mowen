# pptx 版面框的 rot／flip：五种画法出口都吃到（`a:xfrm@rot` → 纸面实形）

日期：2026-11-04。批次 #47。未提交。产品码只动 `internal/slideproc/html.go` 一枚（判据动 `objects_test.go`，夹具动 `e2e/lib/make_pptx.js` 等三枚）；
`model.go` 的角度读数与组合叠加本来就有，本批没动它——变的只是那枚读数能不能过河到五族 CSS。

## 1. 这一批解决的是哪一个坏法

改之前：`a:xfrm@rot` 确实读进了 `frame.rot`，但往 CSS 递那一句住在 `shapeHTML` 里 `switch sh.kind` **之后**。
`pic` 与 `table` 两支各自提前 `return picHTML(sh, st)` / `return tableHTML(sh, st)`，把那枚 `style` 收走往外拼，
于是它们永远收不到 `transform`——症状是：一份斜着排的真稿子（旋转的插图、带角度的正文框、翻过来的连接线）
在我们纸上全是横平竖直，而 PowerPoint 的截图里是斜的。`hole`（画不出的那一族留的占位框）不经那枚 `style`，
同样不斜；`line` 那一支自己算端点，但端点只按外接框对角摆，`flipH` 不参与，翻过的线画成没翻。

参考项目对照（`D:\dev\gencode\workspace\agent\grok\agent\doc\roe-desktop`）——这一族的证据是 **A 档**，
而且是本回合审计里唯一一枚「在盘上、函数体自己算」的几何依据：

- `crates/slint-shell/src/geom.rs:141 line_endpoints(x, y, w, h, rot, fh, fv)`：
  内部的 `pt(lx, ly)` **先**按 `fh`/`fv` 乘符号，**再**绕框自身中心做 `center + (x*c − y*s, x*s + y*c)`。
- `crates/slint-shell/src/geom.rs:140` 那句注释写明「先翻转后旋转（与后端渲染一致）」。

也就是说：角度与翻转的**叠加次序**在参考实现里是钉死的，不是风格问题。我们这一批的端点算式照搬这一枚，
金色数字由它逐条转写而来（见 §5）。这一族另外两件事——每种形状具体长什么轮廓（`a:prstGeom` 的预设几何）
与渲染管线——住在盘外内核（`../../../roe/*`，那棵树不在盘上），所以本批不宣称抄了它的读接口。

## 2. 判据的出处（四条口径，各钉一次）

规范：ECMA-376 §21.2.3.9 `CT_Transform2D` —— `rot` 是**度的 60000 分之一**，`flipH`/`flipV` 是缺省假的开关。

① **rot 是版面框的属性，不是某一族形状的属性**。所以那一块必须落在按 kind 分派**之前**
   （`html.go:75`）。写在 `switch` 之后等于只给矩形一族发旋转，而这一点在页面上是逐族失效的——
   判据必须逐族点名（`TestRotAppliesToEveryDrawnKind`），不能只测「有一枚会转」。
   这一条由变异格 A1 钉死：把那块搬回 `switch` 之后，`pic`／`table` 两支立刻红。
② **端点＝先翻转、后旋转**（参考 `geom.rs:140`）。换序后起点与角度各差出去一大截，
   差值就记在判据那条注释里（`rot30 + flipH`：正序左端点 `311.602540378443905`，换序 `261.602540378443905`）。
③ **线那一支的 rot 只算一遍**。线的角度活在端点里（`lineHTML` 现算 `hypot` 与 `atan2`），
   CSS 里再叠一次就转两遍。判据钉的是 `style` 串里 `rotate(` **恰一枚**
   （`TestLineRotNotAppliedTwice`），不是「角度对得上」——角度对得上时换序的坏法仍能混过去。
④ **CSS 列表的次序就是语义**。`rotateCSS`（`html.go:163`）发的是 `rotate(θ) scaleX(-1) scaleY(-1)`；
   CSS 的变换列表从右往左作用，所以那一串是 R·F＝先翻转后旋转，与 ② 同一式。
   写成 `scaleX(-1) rotate(30deg)` 是 F·R，落点不同——这条由 `TestFlipOrderMatchesReferenceCSS`
   在四支出口上各钉一次（带正文的那一支／图片／表格／画不出的占位框），并反向断言不含 F·R 那一串。

## 3. 读侧的形状

| 环节 | 位置 | 这一处判什么 |
|---|---|---|
| 角度读数 | `model.go:54` `b.frm.rot = float64(r) / 60000.0` | 单位的尺（错十倍＝五支画法一起歪，变异格 A9 钉这一枚） |
| 翻转开关 | `model.go:56-57` + `text.go:50 flipOf` | 缺省为假；`flipH="1"` 才作数 |
| 占位符继承链 | `model.go:347 geomOf`，角度叠在 `:360` | 位置可以从版式／母版继承来，**角度仍照本张** |
| 组合的三条叠加 | `model.go:385 mapInto`，角度在 `:409` | 子框 `rot += 组合 rot`，且子框中心绕组合中心转（`:414-420`）；非等比缩放叠旋转时记 `d.groupRot` 并在页面上如实点名 |
| 出线 | `html.go:75`（四支共用）／`html.go:183`（占位框自拼）／`html.go:199`（线：进端点） | 见 §4 |
| 角度的字符串形状 | `nums.go:124 degCSS` | 纸面与判据只认一种写法 |

## 4. 五处出口（画法 ↔ rot 落在哪 ↔ 无 rot 的对照）

| kind | 出口 | rot 的落法 |
|---|---|---|
| 带正文的形状／矩形／圆 | `html.go` 通用那一支（`switch` 之后继续走） | `st.force("transform", …)`，`rotateCSS` |
| `pic` 图片 | `html.go:246 picHTML(sh, st)` | 吃 `shapeHTML` 在分派前那枚 `style`（这就是本批的病根） |
| `table` 表格 | `html.go:295 tableHTML(sh, st)` | 同上；`display:table` 的元素会吃 `transform`（行与列不吃），浏览器实测见 §6 |
| `hole` 画不出的占位框 | `html.go:179 holeHTML` | 不经那枚 `style`，由它自己拼 `extra`（`:182-185`）：框斜着的话「这里有一张图表，多大、在哪」那句话才指得准 |
| `line` 连接线／线 | `html.go:199 lineHTML` | 不进 CSS，进端点：`ax, ay := -f.w/2*sx, -f.h/2*sy` 后按参考那一式旋转，`length=hypot`、`ang=atan2`（与参考同序） |

`flipH` 参与端点这一条由变异格 A5 钉（把 `flipH` 从端点里摘掉会红），`flipH` 档本身反着走由 A7 钉。

## 5. 金色数字的来历（现算，不是回填）

`TestLineEndpointUsesXfrmRotLikeReference`（`objects_test.go:848`）里那五条端点/长度/角度，
由 `scratch/pptxrot/geom_oracle.py` 独立转写 `geom.rs:141` 现算得到，再抄进判据；
判据自己不与 Python 相连（测试是 Go 侧的），所以这条链是「参考实现 → 夹具数字」，不是「我们的实现 → 我们的断言」。

## 6. 真稿子里这一族到底有多少（现量依据）

两本探针都在 `scratch/pptxrot/`，直接 zip 读包、不落 `/tmp`（Windows 的 python 把 `"/tmp"` 解成当前盘符根目录，
与 Git Bash 的 `/tmp` 不是同一处，那样会静默得到 0 行——0 与「真稿子里没有」同形）。

```
python scratch/pptxrot/rot_owner.py     # SLIDE_PARTS_SCANNED=25  ROT_NE0_TOTAL=12  BY_OWNER=[('pic',3),('sp',9)]
python scratch/pptxrot/flip_owner.py    # BOXES_TOTAL=514  BOXES_WITH_FLIP=40  BY_OWNER=[('cxnSp',38),('pic',2)]  FLIP_BOTH_AXES=8
```

这两本报的就是改之前那份真稿子的账：`rot≠0` 的 12 枚分布在 `p:pic`（3 枚）与 `p:sp`（9 枚）上——
其中 `pic` 那 3 枚正是此前一条 CSS 都收不到的那一族，也就是本批病根在真稿子上的可见面；
带翻转的 40 枚里 38 枚是 `p:cxnSp`（线），对应 §1 那句「翻过的线画成没翻」。
要说清边界：这份稿子里没有 `rot≠0` 的表与图表框，`TestRotAppliesToEveryDrawnKind` 的 pic／table／hole 三族
是照我们自己的五处出口逐族点名（夹具发得出），不是照这本探针的清单抄的——探针只负责回答「这坏法在本机看不看得见」。

## 7. 三把尺子的分工与账面

| 尺子 | 位置 | 钉什么 | 账面 |
|---|---|---|---|
| 行为单测 | `src/internal/slideproc/objects_test.go:848 / :916 / :961 / :979` | 线的端点照参考、五族各吃到 rot、线不转两遍、CSS 里 R·F 的次序 | 4 条；整包 `go test ./internal/slideproc/ -count=1` **150 条全绿** |
| 真浏览器 e2e | `e2e/verify_office_view.js:1140` 起的 R 组（R1~R5）+ `e2e/lib/make_pptx.js:297 DECK_ROT` | `getComputedStyle` 的变换矩阵（只看 HTML 子串分不清「没发射」与「发射了被浏览器丢掉」） | 9 条腿；整本 **PASS=169 FAIL=0** |
| 变异台账 | `scratch/pptxrotmut/run_all.py` | 「搬回 switch 之后」「读了不递」「端点换序」「flip 不参与」「转两遍」「单位错十倍」等各一枚 | 11 格 → **9 KILLED + 2 条阴性对照**，存活 0 |

R 组那九条的形状：R1 先数枚数（夹具退化守卫，缺一枚后面全是空转），R2 逐族量 `matrix()` 的 a/b/c/d 对 `rotMat(deg)`，
R3 量线那根＝对角 `atan2` 再加 `rot` 且 `rotate(` 恰一枚，R4 验没写 rot 的两枚对照 `transform:none`，
R5 验占位框带着 rot 也照常点名。量到的三枚现读矩阵（不是回填）：
pic 45°＝`matrix(0.707107, 0.707107, -0.707107, 0.707107, 0, 0)`，tbl 30°＝`matrix(0.866025, 0.5, -0.5, 0.866025, …)`，
hole 60°＝`matrix(0.5, 0.866025, -0.866025, 0.5, …)`；线那根 `34.93141717813754deg`＝外接框 300×80 磅的对角线角 `atan2(80,300)=14.931…` 再加 `rot 20`。

夹具另起一份 `rot_shapes.pptx`（`office_fixtures.js:242`，名在 `make_pptx.js:321`）而不往共用那份里加：
共用那份 pptx 夹具被 F／K（八页逐页审）／M（段落样式写侧闭环）三组读着，往里塞一枚旋转等于给那三组各添一次「这块为什么歪了」的变量。
新夹具这次给 `make_pptx.js` 添了四项能力：`p:pic`（含 1×1 PNG 媒体与 `slideN.xml.rels`）、`p:graphicFrame` 的表、
`hole` 那族的图表框、以及 `p:cxnSp`。

跑法（`tmp` 那份是构建物，仓库根 `server.exe` 是用户正在跑的，不许覆盖；e2e 的二进制在 `source lib/harness.sh` 那一刻定死）：

```
cd src && go build -o ../tmp/server_rot.exe ./cmd/server
MOWEN_E2E_BIN='D:\dev\gencode\workspace\agent\grok\mowen-go-v\scratch\pptxrot\server_rot.exe' bash e2e/run_office_view.sh
```

变异台账跑的是**整包不带 `-run`**（`html.go:75` 那一块是五族共用的出口，只点名四格靶子会让「rot 只给了矩形一族」
这类坏法从别的用例眼里溜掉）。每格 `-count=1`，跑前先做无变异基线（四格绿），每格还原后按 sha256 复核。
账面由脚本自己的 `CELLS` 落 `scratch/pptxrotmut/ledger.md`，不手抄。

## 8. 刻意不做与已知未修（等裁定）

1. **没另加一本结构围栏**。这一批的「那块必须在 `switch` 之前」由两样东西钉住：`TestRotAppliesToEveryDrawnKind`
   逐族点名 + 变异格 A1（搬回去就红）。再写一本读源码行序的围栏是第三份同一判断，属装饰；
   如果要把「源码次序」本身当契约钉（防后人重排时不看行为用例），那要补的是围栏而不是别的，这一条留给裁定。
2. **组合内非等比缩放叠旋转**：真实轮廓会被剪切（skew），我们的 `frame` 只带一个角度，页面上靠 `d.groupRot`
   如实点名而非画错（`model.go:412`）。要真画对得把 `frame` 换成 2×2 矩阵，那是版式承诺，不在这一批。
3. **`a:prstGeom` 的预设轮廓**（圆角半径、五角星那族）不在本批：几何在盘外内核，参考的盘上代码零读 `prstGeom`
   （见批次 #46 的裁定项）。本批只负责「版面框的角度与翻转」，不管轮廓长什么样。
4. 翻转在 `pic` 上与图片内容同向镜像——这是 PowerPoint 的行为（`scaleX(-1)` 作用于整枚元素），
   判据钉的是这一枚 CSS 形状，不是「我们以为它该怎样」。
