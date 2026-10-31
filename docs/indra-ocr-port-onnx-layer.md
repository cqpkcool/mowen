# Indra OCR 1.1 的纯 Go 移植：`src/internal/engine/onnx/` 里 `indra_*` 这一族的实现文档

目录：`src/internal/engine/onnx/`（只讲 `indra_*.go` 那三十本——十八本产品码 + 十二本对拍，PP-OCR 那一路另见 `docs/ocr-engine-tiers-named-local.md`）
状态：**逐层复刻已完成，接线一行没做**。2026-10-28 实测 `grep -rln indra src/internal --include=*.go` 除本目录的
`indra_*.go` 之外**零命中**——今天没有任何消费者会跑到这一族，它是等着被接的一层。
对应裁定（原话）：

> 增加Indra OCR 1.1 确实基于 ONNX Runtime,集成这个功能。
> 可以同时支持:ch_PP-OCRv4  PP-OCRv6 indra 自带ocr(window) 通过从下拉框配置来现实。

四条已拍形的口径（不是本文的推论）：

1. **集成形态＝纯 Go 重实现 ONNX 流水线**，不起 Python 子进程；
2. **依赖供给＝打进桌面交付包**（onnxruntime 那一份）；
3. **覆盖范围＝三处消费者一起切**（`image_ocr` / `desktop_ocr` / `desktop_perceive`）；
4. **OpenRAIL-M 的裁定＝只本机自用、不分发** ⇒ 模型文件不进交付包，接线档在模型缺席时必须
   显式报「模型不在盘上」，不许静默回退到 PP-OCR。`pack_desktop.bat` 那一条仍待用户话。

---

## 1. 为什么要在 Go 里逐位复刻 cv2 与 numpy

Indra 的 det 输入是一张 cv2 重采样出来的图，行框由「核心概率过 0.5 的连通域」决定——**像素差 1 就可能
少检出一行**。识别侧同理：行带的宽由直方图分位算出，分位的插值口径差一档，补白张量就差一列，
CTC 的贪心折叠就可能多吐一个字。所以这一族不能写成「OpenCV 大意如此」，只有两条活路：
要么调 Python（裁定 1 禁了），要么把 cv2/numpy 的**数值形状**搬过来。搬的依据是 golden：
每一层的期望值都由真实现（`venv2` 里 `indra-ocr==1.1.2 + opencv 5.0.0 + numpy 2.4.6 + onnxruntime 1.29.0`）
现跑现记，本仓一个期望值都没手写。

浮点细节三处最容易被「优化掉」，各自的账都点名过：

- **取整**：Python 的 `round(v, n)`（`indraRoundPy`，先 `FormatFloat` 再 `ParseFloat`）与 OpenCV 的 `cvRound`
  都是**四舍六入五取偶**，Go 的 `math.Round` 是平局向上（`indraRoundHalfEven`、`indraSaturateU8`）；
  `unrotate_box` 的十分位与装配段的「一位 / 四位」都从 `indraRoundPy` 的 `n` 出，别各写一处；
- **收口时机**：源里 float32 数组上的除法与减法就在 float32 上做，一路用 float64 再窄回来会差末位
  （`indraOrientInput`、`indraPageToInput`）；
- **求和顺序**：numpy 的 `.mean()`/`.sum()` 是 pairwise 分治，顺序累加差一两个 ulp（`indraCtcConfidence`），
  而判据比的是**位形**。
- **FMA 折不折**：整页仿射（`indraWarpAffine8U`）不是一个式子，是 OpenCV 5.0.0 在 AVX2 上的**两段**——
  前 `w-w%16` 列走向量支（`v_fma`，坐标乘加与双线性插值都只舍一次），余下那几列走标量支（普通两次舍入的
  另一种结合序）。`indraFMA32` 用 `float64` 中转来复刻单次舍入（两枚 float32 的积在 float64 里精确，
  加法在页坐标域内不出 53 位），分组的列数由 `indraWarpBlock=16` 钉住。账在 `probe_warp_fma.py`：
  与它逐字节相同，而「不作 FMA」在 tilt5 上差 46 枚像素（整页 e2e 里顶翻一行置信度的第四位小数）、
  「uf=32」在 36 张噪声页上差 35 枚、「uf=8」差 16 枚。

## 2. 文件地图（十八本产品码 + 十二本对拍）

产品码全部带 `//go:build cgo`，**唯一例外**是 `indra_consts.go`——它带标签是为了守住 `consts.go` 顶上那条
不变量（「本文件是 onnx 子包里唯一不带 cgo 标签的文件」）：Indra 的文件名/张量名只给 cgo 那侧的流水线用，
非 cgo 构建里一个读者都没有。它与 PP-OCR 的 `consts.go` 分开住还有一条承重理由：交付包围栏
（`internal/app/desktop_pack_fence_test.go`）**从 `consts.go` 解析模型文件名**并要求打包脚本带上同一些，
而按裁定 4  Indra 的模型不进包——名字写进 `consts.go` 就等于让围栏去逼打包脚本分发模型。

| 文件 | 行数 | 住什么 | 源对照 |
|---|--:|---|---|
| `indra_consts.go` | 119 | 常量单一出处：六会话文件名、张量名、几何口径（`indraOutStride`/`indraInputMult`）、阈值与分派线（0.5/0.95/0.3/45.0）、`indraVertical=4` 那一档 | `pipeline.py` 的模块级常量 + 实测张量名 |
| `indra_resize.go` | 320 | OpenCV 5.0.0 重采样的逐位复刻（uint8 单通道的 INTER_AREA 三条路径 tab/fast/linear 与 INTER_LINEAR），含 `indraRoundHalfEven` | `cv2.resize`（refs 源码 + golden 的 `arr/*.npy`） |
| `indra_det.go` | 175 | 检测层：一页灰度 → det 输入张量（补 32 倍数、墨度反相），det 输出 `[1,3,h,w]` → 行框（连通域、核心带收缩、上下边距通道） | `det_post.py` 的 `page_to_input` / `decode` |
| `indra_rec.go` | 219 | 识别层的「行带准备」：深浅判定、单行裁切（pad_y/pad_x 都按**行高**算）、按宽分箱、补白成张量 | `rec_preproc.py` 那 146 行 |
| `indra_ctc.go` | 181 | CTC 解码：贪心折叠、时间步→页坐标、置信度（pairwise 求和）、多条读法的择路 | `pipeline.py:466-514` |
| `indra_vocab.go` | 258 | `meta.json` 四套字表的读取与 `Vocab.decode`（码位而非字节、`isalpha` 的 Unicode 属性、NFC 的 UAX #15 形状） | `vocab.py:159-246` |
| `indra_orient.go` | 83 | 页级方向：orient 读的 768×768 方图，类概率→「逆时针几圈」（平票取靠前、升宽后严格大于 0.95），竖排页判据 | `pipeline.py:204-213`、`:660-674` |
| `indra_script.go` | 171 | 行级分派：script.onnx 概率→组名与确定旗，再由路由建出各会话的读取批次 | `pipeline.py:539-561`、`:440-460` |
| `indra_page.go` | 195 | 页级转正的**置换那一半**：preview 缩略（`s>=1` 原样返回同一枚数组）、`rot90` 的 k→圈数表、`unrotate_box` 的斜角回映（夹四边 + 十分位平局取偶）、竖排页框映回原页 | `pipeline.py:152-161`、`:189-201`、`:763-767`、`_turn:691-713` 的三次 rot90 |
| `indra_skew.go` | 452 | 页级转正的**仿射那一半**：`np.arange` 的 double 填法、`warpAffine` 的逐像素复刻（向量支/标量支两段 + 两种边界 + `v_fma` 的单次舍入）、行锐度打分、三层斜角搜索、`_turn` 的整条链 | `pipeline.py:102-146`、`:180-186`、`:691-713` |
| `indra_order.go` | 823 | 阅读顺序（L6）：`line_features` 的十六列、`order_top_down`（CPython 平局取偶）、XY-cut 与它的分块版（段内下标→页下标的两处重映射）、`_cluster` 的平均连接、`decode_order` 的行和排名 + 插入式局部搜索、`decode_blocks_order` 的块内/块间两段，最后是一条**调用闸门**（`n<2 or !hasOrder` 只走 XY-cut 基线） | `order_post.py` 整本 + `pipeline.py:638-659` |
| `indra_order_tables.go` | 1505 | 由 `mk_order_tables.py` 从**真运行时节**生成的四张码位表（`isdigit`/`isupper` 的 Python 口径、`unicodedata.east_asian_width` 的双宽表、句末字符集）。**别手改**——它是 CPython 与 Go 的 `unicode` 包取值不一致那两条的证据本体 | CPython 3.11 的 `str.isdigit`/`str.isupper`/`unicodedata` |
| `indra_rtl.go` | 251 | RTL 视觉序（`is_rtl`/`_is_ltr`/`has_rtl`/`rtl_base`/`clusters`/`_kind`/`_runs`/`_mirror`/`flip`）：`_decode` 的字符 token 支路「NFC 之后 `has_rtl` 就 `flip`」，`flip` 是它自己的逆 | `rtl.py:34-128`、`pipeline.py:589-600` |
| `indra_rtl_tables.go` | 1968 | 由 `mk_rtl_tables.py` 从产 golden 的那份运行时（CPython 3.11.16 + unidata 14.0.0）生成的三张 bidi 表与结合码位段。**别手改**；三张表**不能合并**（数字在 RTL 文里不翻，而 `rtl_base` 的 `lt` 只数强 L） | CPython 的 Bidi_Class |
| `indra_split.go` | 491 | 整页流水入口里「recognize 之后、阅读顺序之前」的四道算式：`_is_space`/`_decode`/`gutter_cuts`/`split_line`/`tidy_lines` 与五枚常量（SPLIT_GAP/CELL_GAP/GUTTER_GAP/GUTTER_EDGES/MARKER_GAP）。不碰 ONNX 会话，只看 token 清单与行框 | `pipeline.py:563-582`、`:586`、`:589-600`、`:602-636`、`:928-992` |
| `indra_assemble.go` | 170 | 装配段的**行输出路**：页面基向（整页 RTL 字母严格过半）、`geo` 的 float32 左右镜像、切段→`tidy_lines`、竖排的 xycut 块序、收尾取整到一位/四位。阅读顺序本体留在 `indraOrderFn` 接缝后面，由接线那批塞真实现 | `pipeline.py:792-824`、`:853-863` |
| `indra_engine.go` | 555 | 会话层与 recognize 回路：六枚会话的开启（必需 det/rec/meta.json，`rec.int8.onnx` 在盘上就优先用它；可选 order/orient/script/`rec_<组>`）、det 的自适应重检与 `÷scale` 夹页、分派→分箱→逐批解码→择路整条 recognize。`recRun`/`scriptRun` 是两条接缝：产品侧走 ORT，判据侧拿 npz 回放（`idx` 只有判据侧读） | `pipeline.py:266-374`、`:380-403`、`:404-514` |
| `indra_entry.go` | 264 | **整页入口**：`readPage`（源 `__call__`，preview → `estimate_skew` → 方向模型读「按行角转正过的缩略图」→ `_turn`）与 `readTurned`（源 `_read`：转正 → det → recognize → assemble → 三处收尾）。阅读顺序在这里接真实现，模型缺席就走 XY-cut 基线；order 会话的三枚输出由 `indraOrderOutputs3`/`indraCropCols` 收成解码要的形状 | `pipeline.py:716-731`、`:733-771`、`:638-659` |

对拍十二本（每本管哪几层见 §4）：`indra_det_golden_test.go` 448 / `indra_rec_golden_test.go` 491 /
`indra_ctc_golden_test.go` 646 / `indra_route_golden_test.go` 721 / `indra_page_golden_test.go` 363 /
`indra_skew_golden_test.go` 568 / `indra_order_golden_test.go` 667 / `indra_rtl_golden_test.go` 298 /
`indra_split_golden_test.go` 534 / `indra_assemble_golden_test.go` 207 / `indra_engine_test.go` 200 /
`indra_page_e2e_golden_test.go` 234（**开真会话的三本都在这一簿**：14 页整条链对 `page.json`，竖排 k=4 的两例对
`page_vertical.json`，tilt60 那一页对 `page_tilt60.jsonl`；上一行那本不开会话）。

## 3. 层与顺序：做完了什么、什么没做

| 层 | 内容 | 状态 |
|---|---|---|
| L1/L2 | det 预处理 + DB 式后处理 | 已落地，判据在 det 那本 |
| L3/L4 | 行带准备 + 识别解码（含字表） | 已落地，判据在 rec/ctc/vocab |
| L5/L7 | 脚本分派、方向判定、坐标回映（含斜角搜索整条链） | **本批收口**：置换在 `indra_page.go`、仿射与搜索在 `indra_skew.go` |
| L6 | 阅读顺序（order.onnx 四头 + XY-cut 回退那条基线） | **本批收口**：`indra_order.go` + `indra_order_tables.go`，判据在 `indra_order_golden_test.go` 的十二本 |
| RTL | 视觉序（`_decode` 的字符 token 支路） | **已落地**：`indra_rtl.go` + `indra_rtl_tables.go`，判据在 `indra_rtl_golden_test.go` 的四本 |
| 行切分与清理 | `_decode`/`gutter_cuts`/`split_line`/`tidy_lines` 四道算式 | **已落地**：`indra_split.go`，判据在 `indra_split_golden_test.go` 的六本 |
| 装配段行输出路 | `assemble` 从「行框 + 读法」走到 `page.lines`（页面基向、`geo`、切段、竖排块序、取整） | **已落地**：`indra_assemble.go`，判据在 `indra_assemble_golden_test.go`；832-852 与 page_blocks/markdown/pictures 刻意不搬，见 §6 |
| 会话层与 recognize | `OrtOCR.__init__:266-374` 开六枚会话、`detect:380-403`（含自适应重检与夹页）、`recognize:404-514`（分派、分箱、逐批解码、择路） | **本批收口**：`indra_engine.go`，判据在 `indra_engine_test.go`（胶水七支）与 `indra_ctc_golden_test.go`（291 枚行框走产品回路）；ORT 的真 Open/Run/Close 由整页 golden 钉 |
| 整页流水 | `__call__:716-724`（preview → 测角 → orient 读转正页 → `_turn`）与 `_read:733-771` 的胶水 | **本批收口**：`indra_entry.go` 的 `readPage`/`readTurned`，判据是整页 e2e（14 页对 `page.json`）、竖排那一本（k=4 两例）与 tilt60 那一本（单页钉「先按行角转正再读 orient」）——这一族**第一次**有真会话把 ORT 的 Open/Run/Close 走通 |
| 接线 | 配置第 4 档 + 三处消费者全切 + 档位清单围栏与工具描述同步 | **未做**（任务 #6） |

也就是说：整页入口已经能从一页灰度读到行清单（文本/框/置信度）与 `rotation`/`skew`/`vertical`，
但这张门还没有任何消费者在敲——接线那一批要把 `readPage` 包成 `engine.OcrEngine`，并且第一件事是
「模型不在盘上就明说」。现在这条报错路径只有 `indraModelsDir`/`openIndraSessions` 的判据
（`indra_engine_test.go` 的 `models_dir`/`open_errors`）在读。

## 4. 判据与基准的分工（十二本账、十一个记录器，复算探针见下）

**账**（全在 `scratch/indra/`，`.npy` 那 167MB 不入库；目录不在盘上时判据 Skip，所以台账有 preflight 挡假绿）：

| 账 | 笔数 | 谁记的 | 钉住哪几层 |
|---|--:|---|---|
| `goldens/<页>/stages.jsonl` + `arr/*.npy` | 14 页 | `golden.py`（给 `pipeline.py` 每个函数套壳，入参与返回原样落盘） | det/rec/ctc/orient/script/page 的真数据支 |
| `goldens/vocab_decode.jsonl` | 957 | `vocabgolden.py` | 字表解码（四套表各铺开取值域，含谚文连排那 161 枚） |
| `goldens/page_boundary.jsonl` | 50 | `pagegolden.py` | preview 缩小支、rot90 的 k 表、unrotate 的四种夹法与十分位平局、竖排回映 |
| `goldens/route_boundary.jsonl` | 24 | `routegolden.py`（挂替身会话直接调**真** recognize） | 方向阈值、行级分派、页级路由（竖排与二分类那两支盘上模型走不到，只能由替身记账） |
| `goldens/skew_boundary.jsonl` | 105 | `skewgolden.py` | arange 21 / ink_thumb 6 / warp 29（其中 tie_* 那 8 笔专门踩 .5 平局，另有两组 150×200 与 150×208 的噪声页分开「向量支吃多少列」）/ sharpness 8 / estimate_skew 34（含 14 页真页，每页另带三段候选清单的 trace）/ turn_skew 7 |
| `goldens/order_boundary.jsonl` | 69 | `ordergolden.py`（八族：features 13 / top_down 8 / xycut 9 / blocks 6 / cluster 9 / decode_order 7 / blocks_order 9 / dispatch 8） | 夹具够不到的 L6 取值：非 ASCII 的 `isdigit`/`isupper`、句末十一枚、cy/step 恰 .5 的平局取偶、横竖缝恰等宽、gap 恰等于 `min_gap×中位行高`、聚类均值恰 0、**组大小与「少并一份和」决定下一跳**、**三块且成员数不齐时分母决定块序**、cls 的三类网格标签与 `cls=None`、调用闸门两支持票的差分 |
| `goldens/rtl_boundary.jsonl` | 54 | `rtlgolden.py`（四族：segments 4 / flip 35 / runs 11 / mirror 4） | 四张码位表的完整闭区间清单与码位总数、真 `flip` 连 clusters/kinds/两支 `_runs` 的跨度一起记（只比落点串会放过两处一起错而互相抵消）、镜像只作用于 cluster 首枚 |
| `goldens/split_boundary.jsonl` | 89 | `splitgolden.py`（六族：consts 1 / is_space 7 / decode 12 / gutter 14 / split 18 / tidy 37） | 阈值与**恰等于阈值**、窗沿恰相等、行重叠恰一半、最近那枚的平局取下标小的、记号并 token 的四态；出厂表只有一枚空格 ⇒「同名 token 取最后一次」的唯一读者是账里那两笔**合成表** |
| `goldens/assemble_boundary.jsonl` | 17 | `assemblegolden.py`（替身会话调真 `assemble`、阅读顺序换桩） | 页面基向（平局/空页/只有数字/音符不算字母/数字不算字母）、`geo` 镜像与它收到的数组 dtype、切段→tidy 的后果与两处 `round` 的边界（含平局的半取偶）、竖排两态（有/无布局头，RTL 竖排页吃**没镜像**的框）、「读法比行框少」的截断 |
| `goldens/<页>/page.json` | 14 页 | `golden.py`（`OrtOCR.__call__` 整页跑完现记，`turn=True`） | 整页入口：每行文本/框四位/置信度四位 + `rotation`/`skew`/`vertical` 三枚页级字段（291 行 / 13 页非空） |
| `goldens/page_vertical.json` | 2 例 | `verticalgolden.py`（强制 `k=VERTICAL` 调真 `_read`） | 竖排那一支的入口：korean_letter 58 行 + twocol 1 行，`rotation=0`、回映 `W` 取转正后那页的高、整页交 cjk |
| `goldens/page_tilt60.jsonl` | 1 例 | `tilt60golden.py`（真 `OrtOCR.__call__(turn=True)`） | 「先按行角转正、再读 orient」那三行：14 页里只有 tilt5 够得到 `DESKEW_MIN`，而它转不转正都是 k=0（两种输入的最大类概率差 5.31e-06）；tilt60 是 ±45 搜索范围之外的一档（落点 +30），未转正的缩略图 orient 读 0、转正后读 1 ⇒ `rotation=90` / `skew=30` / 18 行 |

**探针**（判决落笔前先量的那几把，改口径时先复跑它们）：`probe_arange.py`（numpy 填法在 477 个三元组上逐位相同，
而 naive 式 420 个不等、逐项累加 32 个不等）、`probe_warp_fma.py`（整页仿射的两种结合序与 `v_fma`：tilt5 上
「不作 FMA」差 46 枚、「向量支吃整行」与「uf=16」逐字节相同，36 张噪声页上 uf=32 差 35 枚、uf=8 差 16 枚）、
`probe_warp_v4.py`（两种可移植形状与 17 笔仿射、31 笔落点角）、
`probe_turnwarp.py`（`_turn` 输出页的逐枚账，含唯一的真页那一笔 80×60）、`probe_skew_order.py`（`np.argsort`
不稳定与 CPython `set` 迭代序这两处平局的实测样式）、`probe_saturate_tie.py`（现数旧 17 笔仿射与 2273 枚打分像素里 `tie_pixels=0`——「平局取偶」那条规则在本账上**一枚都量不到**）、`probe_tie_reach.py`（.5 只在 ±90/270 且 w 或 h 为奇数时成批出现；真实现给 1889 枚平局的**全部**取偶，平局向上只对上一半）、`probe_coarse_tie.py` 与 `probe_fine_tie.py`（搜索两处「并列取谁」的取值域：25 种页型 ×46 枚粗搜分数的次高与第三高最小差 3816，20 种页型的精修段最大值出现次数恒为 1）、`probe_orient_tie.py`、`probe_threshold.py`、`probe_domain2.py`；L6 那一路另有四把——
`probe_order_sem.py`（`np.argsort` 缺省 introsort 与 `kind=stable` 在两处给不同序的实测样式，第 12 条）、
`probe_order_ties.py`（14 页真数据里 118 笔 xycut 与 13 笔 decode_order 的 argsort 键**一枚重复都没有**，
所以平局那条只在边界账上量得到）、`probe_feats_ulp.py`（十六列里只有 `np.log` 那两列差 160/4656 枚、最大 2 ulp，
其余十四列逐位）、`probe_blocks_den2.py`（三块 2/1/2 时把两种分母各喂真 `decode_order`，
`[2,1,0]` 对 `[0,2,1]` 那一枚配置就是 OD26 的靶子；两块页上分母只是同一个正因子，翻不动）。

三条**口径级**承诺，写死在判据里：

1. 期望值只准来自真实现（`MEMORY` 里那条 golden 规则）；换写法前先量，别拿「应该一样」当证据。
2. 零容差是量出来的，不是假设：仿射 29 笔逐枚相同（旧 17 笔由 `probe_warp_v4.py` 量出 `worst_pixel=0`，tie_* 那 8 笔由判据现跑现比，平局像素正是它们唯一能证的事，两组宽噪声页现跑现比向量支与标量支的结合序）、落点角 31 笔 `mismatch=0`、`_turn` 输出页 `worst_pixel=0`。
   所以这三本都是逐枚/逐位比，加了容差等于作废「逐位复刻」的承诺。
3. 平局不在契约内：`np.argsort` 的 introsort 与 `starts` 那枚 Python `set` 的迭代序都是隐式顺序，只在
   「不同角度并列第一」时改变落点。账里每一笔记了 `winner_unique`，Go 侧判据现查这一旗——旗倒就 Skip 那一笔。
   目前 31 笔非空白全是 unique=1，所以契约在这些页上是确定的。
   因此台账里 SK22/SK23（粗搜前两名的并列取法、精修段首个最大值取第一枚还是最后一枚）登记成**对照**：取值域由 `probe_coarse_tie.py`/`probe_fine_tie.py` 现算（本账一处并列都没有），而真并列时期望本身定不下来——numpy 缺省 argsort 是不稳定 introsort，`near` 的次序又来自 `{0.0, *starts}` 那枚 `set` 的迭代序。哪天这两格变红就是取值域动了。

## 5. 台账：`scratch/indramut/`

351 格（其中 29 条对照：CTRL 那十四格、PGC1/2、O10/O11/N3/N7、SK22/23、OD21/22/23/29、T18、AS13/14），
判据是 §4 那五十四本对拍（`GATES` 清单）。账面数字（KILLED/对照/ERROR）只认 `ledger.md` 开头那两行——它由
`run_all.py` 每次现算，别从本文抄。
L6 那一路是 OD 系列三十格（features 的十六列与码位表四格、top_down 的平局取偶、XY-cut 的两处段内下标重映射、
分块那道的缝宽闸、聚类的 0 闸与分母与和、decode_order 的收益闸与种子、网格三类标签、块间的转置读与分母、
以及调用闸门那两支）。RTL 视觉序是 RT 系列、行切分与清理是 SP 系列、装配段行输出路是 AS 十四格
（页面基向的分界、`isalpha` 的宽松化、镜像的右式与宽度、只翻 RTL 页、两处 `round` 的位数、`note` 与竖排支、
块序吃哪份框、三路 zip 的截断、收尾取序；另两格对照钉「少一路截断」与空页闸在 Go 侧是装饰）。
会话层与 recognize 产品化是 EN 二十六格：median 的奇偶与 float32 差、自适应复检的七条分支、`÷scale` 与四条夹页、
会话表的组名键序与 script 闸、字表按会话名取、模型目录拼法、`mask.onnx` 与缺 `meta.json` 两条硬错的先后，
以及 recognize 里的择路初值、基识别器读三行窗口、竖排页整页交 cjk、分派批次按组内位置取行带。
整页入口是 ET 九格（`page.skew` 取两位、`rotation` 只在非竖排记 `90k`、斜角回映只在真转过时做、
竖排回映的 `W` 取转正后那页的高、`turn` 取反、方向模型的输入先转正行角、orient 缺席就给 0、竖排旗、
装配段的宽高吃转正后那页）+ CTRL15（「模型缺席走 XY-cut 基线」那半支在夹具上零读者）；
斜角那一路的 SK29~SK32 钉向量支的边界（尾列也走向量支、分块 16 改 32、`v_fma` 折成两次舍入、
坐标乘加不折 FMA），其中 SK29/SK30 由两组宽噪声页杀红。
跑法与所有台账同一条律：

```
python -X utf8 scratch/indramut/run_all.py drycheck          # 只核锚点命中数
python -X utf8 scratch/indramut/run_all.py only SK1 SK7 ...   # 只跑点名的格，不写 ledger.md
python -X utf8 scratch/indramut/run_all.py                    # 整本，生成 ledger.md
```

`preflight()` 挡的是这本账最坏的失败方式：`go test` 对 SKIP 返回 0，golden 目录不在盘上时每一格都会
「活下来」，账面看着像全绿的证据。所以 preflight 逐条点名要 `--- PASS:`，缺一条整本不作数。
斜角那一路的格子是 SK 系列（栅格填法 / 墨度缩略 / 仿射分组与边界与平局取偶 / 打分的差分基 / 搜索的两道栅格与空白闸 /
三段候选清单逐笔 / `_turn` 的圈数与归零），逐条判决在 `ledger.md`。
L6 那三十格里有两条**回归格**（OD15/OD18：分块递归里没把段内下标映回页下标）——移植时真错过的那一处，
红过之后留在账里；另有三格登记成对照（OD21 收益闸、OD22 种子序符号、OD23 行和归约口径），
理由逐条写在格子的说明里并由账面**每次现算**，不是抄在文档里的旧实测。
候选清单那一本（`TestIndraSkewTraceGolden`）钉的是**只比最终落点分不开**的那一族改动：粗搜栅格少尾角、精修段每起点少右端点、定角 11 枚变 10 枚、`starts` 丢了 0.0，这四改在 34 笔账上落点一枚都不动（实测）。它只对角度不对分数——AVX2 的 FMA 分组与 Go 的逐步 float32 会在个别像素上差 1，分数跟着差到几百（-39 度那枚 830152 对 829818），所以分数不在契约内。

## 6. 刻意不做的事（别当缺陷修）

- **模型不进交付包**：裁定 4。因此 `indraModelSubdir`/六枚文件名都住在 `indra_consts.go` 而不是 `consts.go`，
  交付包围栏看不见它们，也不会去逼打包脚本分发。
- **`assemble` 里 832-852 那段按表头重切单元格的分支**：它要 `layout[2]`，而 `layout` 来自
  `tab = outs[3][0] if len(outs) > 3 and self.table_heads else None`（源:655），`table_heads` 出厂是 False
  （源:262）⇒ `layout[2]` 恒为 None，整段是死支。台账里不设格，`indra_assemble.go` 的头部注释点名了理由。
- **`assemble` 的 `page_blocks`/`page_markdown`/`pictures` 那一半**：本移植的 OCR 出口只交行，
  markdown 与图片没有读者，所以 819-831 里只留下给 `order` 的那两行（`same`/`cls` 只喂那两枚函数，
  搬过来就是空转的矩阵构造）。
- **`indraResizeLinear8U` 的 `areaMode=true` 那一支**：det 侧不可达（缩小必走 tab/fast），留着是给 rec 侧
  按面积法放大裁出来的行带用的。台账里登记为等价变异，不设格。
- **`indraInvertAffine` 里行列式为 0 那一支**：入参只有 `getRotationMatrix2D(·, angle, 1.0)`，尺度恒 1、
  行列式恒 1，照抄 OpenCV 的「倒数当 0」而不补错误分支。
- **两处显式报错**（`indraOrientation` 的空概率向量、`indraLineGroups` 的分组表为空）：源里那两处压根不报错
  （IndexError 与空数组 argmax），换 error 只为不 panic，夹具与真模型都走不到，故不设格。
- **`mask.onnx`（CenterMask）不搬，盘上出现它就报错**：`openIndraSessions` 的头一件事就是看这枚文件，
  在盘上就回「这一版没有搬 CenterMask」。理由是同一份模型文件夹让 Python 与 Go 读出两样文字，
  比「这档不可用」坏得多（`pipeline.py:428-431` 那道掩膜）。这条是**刻意的硬错**，不是漏移植，
  由 `indra_engine_test.go` 的 `open_errors` 钉住。
- **`lm.npz`（beam search）/`math.py`（公式行）/线程池不搬**：出厂包 `meta.json` 不带 `lm_params`
  （源:355-374 那条支永不进），公式行没有产品出口；源里 `ThreadPoolExecutor`（源:277-282）存在的理由是
  OpenCV 会释放 GIL，而本仓的行裁切是纯 Go，交了线程也只是抢同一颗核。
- **`rec.int8.onnx` 只在盘上有时才用**（源:322-325）：模型的量化档由模型目录自己定，Go 侧不做档位选择。
