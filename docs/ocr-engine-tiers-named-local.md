# 点名本地模型那一档（PP-OCRv6）的实现文档

对应目录：`src/internal/engine`（档位工厂）+ `src/internal/engine/onnx`（那一本模型的登记与读数）。
系统自带 OCR 那一档另见 `docs/winocr-system-ocr-tier.md`；本篇只讲「用户点名要哪一本本地模型」这条链。

## 1. 为什么要有第二本注册表：两本注册表语义相反

`src/internal/engine/registry.go` 里并排挂着两条 OCR 注册表，**不是**历史遗留：

| | `ocrRegistry`（:10，切片） | `ocrTierRegistry`（:41，`map[string]*ocrTierEntry`） |
| --- | --- | --- |
| 服务谁 | `local` 档 | `v6` 及往后任何「点名某一本模型」的档 |
| 语义 | 按注册顺序挑一个 `Available()` 的，全不可用就降级到 BYOK 兜底 → 桩 | 点名哪本就跑哪本，跑不了就把原因原话抛出去 |
| 入口 | `NewOcrEngine()` | `ocrTier(tier)`（:57） |
| 登记 | `RegisterOcr(e)`（:44），交实例 | `RegisterOcrTier(tier, build)`（:51），交构造函数 |

把 v6 塞进第一条链的后果是可观测性归零：`local` 可能挑中 v6（或 vice versa），两本的 `detThresh`/`detUnclip` 不同，
检出的框会跟着「谁先注册」漂，而面板上写的档位与实际跑的那本就此脱钩——这一条既看不见也报不出。
所以 `src/internal/engine/onnx/register.go:23` 只调 `RegisterOcrTier`，
并由 `ocr_v6_bundle_test.go:339 TestV6IsNotInTheFallbackChain` 用文本围栏钉住（`register.go` 里 `engine.RegisterOcr(` 恰好 1 次）。
这条围栏为什么只能静态量：本机 v4 排在链首，把 v6 也 `RegisterOcr` 进去行为一个字都不变，判据跑不出红。

`ocrTierEntry` 用 `sync.Once` 懒构造，是因为一本模型的权重是几十兆；缓存里同时存成功那枚引擎和失败那句原话（`why`），
所以「模型不在盘上」只会在第一次点名时探一次盘，之后每次选这一档都原样重播那句报错，而不是每轮重新走一遍目录。

## 2. 文件地图

| 文件 | 住什么 |
| --- | --- |
| `internal/engine/ocr_model.go:94 OcrSelection` | 选型输入：`Kind`/`ModelConfig`/`Prompt`/`MissingReason` |
| `internal/engine/ocr_model.go:120 NewOcrEngineFor` | 工厂入口，按 `Kind` 分派；每一档的出口都在这一段注释里写清 |
| `internal/engine/ocr_model.go:148 OcrTierV6` | 档位字面量 `"v6"`，导出（见 §4） |
| `internal/engine/ocr_model.go:158 localTierEngine` | 三条出口：登记成功→那本；构造失败→`misconfiguredOcr`（原话=缺失清单）；压根没登记（非 cgo 构建）→`misconfiguredOcr` 说清是构建形状 |
| `internal/engine/ocr_model.go:173 misconfiguredOcr` | 显式报错占位引擎：`Available()==false`，`Recognize` 直接返回错误 |
| `internal/engine/onnx/paddle_bundle.go:58/76/93` | 一本模型一档的「常量表」：文件名、张量名、`detThresh`/`detUnclip`、`engineName`、`tier` |
| `internal/engine/onnx/register.go:23` | 唯一一处把 v6 构造函数交出去的地方 |
| `internal/engine/winocr/*` | windows 档，与本篇共用同一套档位语义，实现独立成包 |

v4 与 v6 走**同一个** `newPaddleOcrOnnx(bundle)`，差别只在传进去的那张常量表——所以「加一档」不需要复制流水线。

## 3. 面板 → 落库 → 工厂 → 工具，四处接线

1. 面板清单：`internal/config/aimgmt_fields.go:112` 那枚 enum 的 opts —— `{"local", "v6", "windows", "model", "off"}`。
   这是档位清单的唯一出处，下拉框与落盘白名单都读它，别处不许再抄一份。
   1b. 下拉上那行**中文文案**是另一张表：`aimgmt_fields.go` 末尾的 `optionLabels`（键 = `getter 名.取值`），
       由 `aimgmt.go` 的 schema 那一段与 options 同批下发成 `optionLabels`，前端只做 `labels[o] || o`。
       为什么文案必须由后端出：opts 是落盘 token，把它当标签画就是用户 2026-10-29 报的那句「local 指的是什么流程或什么模型」——
       前端原先只给 `defaultMode` 一族备了对照表（`modeLabels`，本轮已删），其余五族一律显示 token。
       整类而不只 OCR 一族：六族 enum 的档位文案全在这一张表里，「加一档忘了写文案」不报错、只是看不懂，所以由判据逐档点名
       （`config` 包 `aimgmt_option_labels_test.go` 四条 + `web` 包 `static_cfg_option_labels_test.go` 一条跨语言缝）。
2. 落库：`config` 的 `ai.ocr.engine`（出厂值 `local`，`resources/ai-default-specs.properties:218`），
   未知取值由 `TestOcrEngineRejectsUnknownValue` 判红。
3. 工厂：`NewOcrEngineFor`（§2）。
4. 工具：`internal/tool/nuphus/bind.go` 的 `ocrSelection` 把配置三格汇成 `OcrSelection`，
   三处 OCR 消费者（`image_ocr`/`desktop_ocr`/`desktop_perceive`）都走这一个入口 ⇒ 切档不会切半截。
   档位不是 `model` 时不碰 DAO，所以纯文件冒烟、无库单测的行为不变。

## 4. 一个字面量为什么要写两遍

`OcrTierV6` 导出，让 onnx 子包的登记、工厂的 `case`、bundle 的 `tier` 字段认同一个写法。
但 `config` 不能反向依赖 `engine`，所以 `aimgmt_fields.go` 里的 `"v6"` 是**独立第二份字面量**——
这是刻意保留的重复，合同两端各写一遍才有对账可言。对账由 `internal/engine/ocr_tier_list_fence_test.go:19
TestOcrEngineTierListRoutesSomewhere` 承担：**现读** schema 里 `ocrEngine` 那一格的 options（本文件不抄第二份清单），
逐条问工厂拿引擎，判据是「拿到的名字不许与 `local` 那条链同名」——`default` 分支就是漏登记那一档的藏身处，
症状是「面板能选、落库成功、跑起来仍是 local」，三处 OCR 出口一个错都不报。
钉「必须等于某个具体名字」会把运气当合同（包测试的二进制里没有对 onnx 子包的空白导入，点名档一律是 `misconfigured`）；
同名才是那条真刀的落点。

同理，`ocr_v6_bundle_test.go:231` 的 `const v6EngineNameLit = "paddle-ocr-v6-onnx"` 是测试自己那份独立副本：
只钉 `Name()` 返回值与产品常量相等，抓不到「两本模型共用一个 engineName」，所以另有一条直接比对
`paddleV6Bundle.engineName != paddleV4Bundle.engineName`。结果里那一栏 `engine` 是「这台机器实际跑了哪一本」唯一的可见证据。

## 5. 判据清单（跑批逐条要见 `--- PASS`；见 SKIP 整本不作数）

| 包 | 判据 | 钉什么 |
| --- | --- | --- |
| `./internal/config/` | `TestOcrEngineOffersEveryTier` | 档位清单**与次序**（名字不写条数，加一档不必改测）+ 逐档写读回环 |
| | `TestOcrSchemaTypesAndShowIf` | 那一格的类型与依赖显隐 |
| `./internal/engine/` | `TestV6TierNeverSilentlyBecomesAnotherModel` | 点名 v6 拿到的必须是 v6；拿不到必须是错误，且报错原话点名 `v6` |
| | `TestOcrEngineTierListRoutesSomewhere` | config 清单 ↔ 工厂 `case` 对账（§4） |
| | `TestWindowsTierNeverSilentlyBecomesLocal` | windows 档同形状 |
| `./internal/engine/onnx/`（`-tags cgo`） | `TestV6TierReachesItsOwnEngine` | 端到端 `Name()` 合同 + 两本不同名 |
| | `TestPaddleV6BundleNumbers` | 出厂读数不许为零、不许低于候选里最好的那枚、整本不许低于同场 v4 |
| | `TestOcrBundlesModelAssumptions` | 张量名/字典行数与构建出的会话对账 |
| | `TestOcrBundleFilesSitWhereTheBundleSays` | 三件套文件名与 `subDir`：`present==3` 过；`0<present<3`＝文件名写错；一个都不在但盘上别处找得到＝`subDir` 写错；否则才是「真的不在盘上」→ Skip |
| | `TestV6IsNotInTheFallbackChain` | §1 那条静态围栏 |
| | `TestPostprocessDetUsesItsOwnThreshAndUnclip` | `postprocessDet` 真用参数（合成图：thresh 0.2→1 框 / 0.3→0 框；unclip 1.4 vs 2.0 宽度差恰好 6 px） |
| `./internal/tool/nuphus/` | `TestOcrSelectionKeepsKindForEveryTier` | 每一档的 `Kind` 原样透传、非 model 档不许带 `MissingReason` |
| | `TestWindowsTierDoesNotQueryModelConfigTable` | 切档不碰 DAO |

## 6. 实测读数（2026-10-28，本机，连跑两遍逐字复现）

夹具：`internal/engine/onnx/testdata/desktop_1080.png`（1920×1080 桌面截图）+ 同名 json 真值，
尺子 `e2eLineAccuracy`（概率图连通域 → 轴对齐框 → 逐行匹配 → 行内 Levenshtein 字准）。

- PP-OCRv4 端到端字准 **0.921**（真值裁基线 0.915）
- PP-OCRv6 端到端字准 **0.942**，行命中 **10/10**、11 枚块
- det 四枚候选（thresh/unclip）：0.2/1.4 = **0.942**｜0.2/2.0 = 0.932｜0.3/1.4 = **0.942**｜0.3/2.0 = 0.932

⇒ **unclip 在这条几何上承重，thresh 在这张夹具上分不出**。出厂取官方 yml 那两枚（0.2 / 1.4），恰好也是四枚里最高的。
`TestPaddleV6BundleNumbers` 的候选清单**必须写死字面量**：早先它引用生产常量拼候选，结果改那枚常量会同时挪走
「被判的那枚」和「对照的那枚」，整条判据跟着常量一起漂，等于没钉。thresh 那条改由
`TestPostprocessDetUsesItsOwnThreshAndUnclip` 在 helper 级钉死。

## 7. 台账：`scratch/v6tiermut/run_all.py`（16 格 = 14 抓 + 2 对照，2026-10-28 全绿）

16 格、`killed=14 survived=0 controls_ok=2 error=0 mismatch=0`；三本包 preflight 各 1+2+6 条判据全 PASS。
两格对照是量出来的等价体：`v6DetUnclip 1.4→2.0` 在常量级会被 B7 抓到，但 e2e 那一路两枚读数在 thresh 固定时确有 0.942/0.932 之差，
所以 B7（改常量）判红、CTRL1（只改注释）存活——同因不同果，各记一格。

windows 档那本台账 `scratch/winocrmut/run_all.py` 同步改了两处：判据名换成 `TestOcrEngineOffersEveryTier`，
C1/C2 的锚点换成现读的 opts 字面量（42 格 = 34 抓 + 8 对照，`mismatch=0`）。

档位文案那一族在 `scratch/ocrmut/run_all.py`（L1~L11 加一格 C-CTRL4 阴性对照；整本 2026-10-29 跑到 63 格 = 59 抓 + 4 对照，`survived=0 error=0 mismatch=0`）：
那十一格改的是文案表、emit 那一处（含把文案下发成 JSON 字符串那一种）、以及前端读文案的那两行，判决由 config 与 web 两包的上述五条判据给出；
C-CTRL4 只把一处措辞换个说法（`工具继续跑`→`工具照旧跑`），必须存活——它证明这把尺量的是「有没有点名跑的是谁」，不是「文案有没有动过」。

## 8. 已知偏差与刻意留手

- **v6 的 `box_thresh 0.45` 与 `max_candidates 3000` 没有落点**：本包 det 后处理是概率图上的轴对齐连通域
  （step=4 采样、面积 ≥100），官方那两枚读数在这条几何里没有被读的地方。这是简化后处理的已知偏差。
- 官方 Hmean 是在它自己的后处理（轮廓 + 多边形 `minAreaRect` + `box_thresh`）上量的，两种几何下同一枚 unclip 系数
  铺出的框高不一样，所以「照 yml 抄」行不行只能在本包这条链上量——这就是 §6 那条判据存在的理由。
- `ocrTierEntry.done` 换成每次重建：产出逐字相同，只是多花时间，性能不在本台账射程。
- **indra 档还没进下拉框**：`internal/engine/onnx/indra_*.go` 已落地 det/rec/CTC/字典/脚本分派/页级转正，
  但缺一枚实现 `engine.OcrEngine` 的引擎、缺斜角那一路（`estimate_skew`/`rotate_page` 要逐位复刻 `cv2.warpAffine`）、
  缺阅读顺序（XY-cut）。补上「一个 `case` + 一行 `RegisterOcrTier` + 一张 bundle 表」就是第五档，见任务 #4/#5/#6。
- `pack_desktop.bat` 要不要把模型打进交付包，仍等用户话（OpenRAIL-M 裁定是「只本机自用、不分发」）。
