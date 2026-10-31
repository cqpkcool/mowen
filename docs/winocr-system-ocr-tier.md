# winocr：系统自带 OCR 这一档的实现文档

目录：`src/internal/engine/winocr/`（新包）＋ 它在 OCR 档位链上的四处接线
状态：2026-10-28 落地，**未提交**。对应需求（原话）：

> 可以同时支持：ch_PP-OCRv4、PP-OCRv6、indra、自带 ocr(window)，通过从下拉框配置来实现

本轮只落 **Windows 自带 OCR**（面板上第 4 档，取值 `windows`）。PP-OCRv6 走盘上模型目录那条路，
尚未接；indra 那一路由另一路会话在写（`internal/engine/onnx/indra_*.go`），本文档不涉及。

---

## 1. 这一包为什么存在，以及为什么是手写 WinRT

`windows` 档要的是「零模型文件、零下载、零外部进程」：机器只要是 Windows 10/11 就带着
`Windows.Media.Ocr` 这套识别器。为了不吃这个前提，本包**只用标准库 + `x/sys/windows`**，
不引任何 WinRT 绑定库，也不引 cgo——绑一条第三方链就把「不需要 .NET / 不需要 Python」这条
承诺换掉了，而交付包（`pack_desktop.bat` 那一路）也随之要多带 DLL。

代价是全部 COM/WinRT 调用靠手写 vtable 直调，于是本包的承重墙不是算法而是**槽号与字节序**：
每一枚 IID、每一个槽号都出自本机 SDK 头（`Windows Kits/10/Include/10.0.19041.0/winrt/*.h`），
注释里的 `源:` 就是那一行；C 形态的 `…Vtbl` 结构体成员序与 C++ 形态的 `virtual` 声明序两处互证。
这条纪律不是洁癖——本包真的栽过一次：`IOcrEngineStatics` 的第 0 枚自有成员是
`get_MaxImageDimension`，凭「属性先排」的直觉从语言表起算，会把上限读成指针值。

## 2. 文件地图（5 本，每本住什么）

| 文件 | 住什么 |
| --- | --- |
| `abi.go` | 运行时类名、IID、vtable 槽号、`bgra8` 像素格式号。**只有常数与出处注释**，没有逻辑。 |
| `winrt.go` | 调用底座：`RoInitialize`/`RoGetActivationFactory`、HSTRING 三件套、`comPtr` 的 `slot/call/qi/release/className`，以及那条把所有 COM 调用收进同一个线程的**工位**（`onWorker`）。 |
| `ocr.go` | 识别链本体：`New`（工厂→上限→语言→引擎→名字自检）、`Recognize`（BGRA 铺像素→`SoftwareBitmap`→`RecognizeAsync`→轮询→行表摊平）。 |
| `abi_contract_test.go` | **不吃真 OCR 就能证**的那几条：BGRA 字节顺序、GUID 尾段字节序、非法字面量必 panic、名字自检判定、零值句柄不静默可用。 |
| `ocr_live_test.go` | **真系统 OCR**跑真夹具（复用 `../onnx/testdata/desktop_1080.*`），量行召回与字准。开关：`MOWEN_WINOCR_E2E_LIVE=1`。 |

坐标货币：`winocr.Block` 与 `engine.TextBlock` 逐字段同形（像素、左上角），但本包**刻意不认识**
`engine` 那侧的接口类型——engine 要反向构造本包，双向 import 编不过；换算只发生在包装层那一行。

工位线程为什么必须存在：WinRT 对象不是天生跨线程可用，引擎在 A 线程造出来、B 线程调用会直接
`RPC_E_WRONG_THREAD`，症状随调度而变。所以本包对外只留 `New / Recognize / LanguageTag` 三个入口，
句柄不外泄，全部调用排在同一条 `LockOSThread` 的协程上。异步结果走**轮询**（5ms 间隔、20s 上限）
而不是 `put_Completed` 回调：挂回调要在 Go 侧自建一枚 COM 委托的 vtable 与引用计数，那是本包
最容易写出 use-after-free 的一段，而一次识别也就几十毫秒。

## 3. 档位链上的四处接线（面板 → 落库 → 工厂 → 工具）

```
面板「OCR 引擎」下拉 ── options 清单（aimgmt_fields.go，4 档有序）
        ↓ UpdateConfig（enum 按名单逐条比对，名单外的值整条丢弃）
配置 getter OcrEngineKind()（aimgmt_runtime.go）
        ↓
工具层 ocrSelection()（tool/nuphus/bind.go：非 model 档不查模型配置表）
        ↓
工厂 NewOcrEngineFor(sel)（engine/ocr_model.go 的 switch）
   ├ local（含空串/未识别）→ NewOcrEngine()：本地 ONNX → BYOK 兜底 → 桩
   ├ windows → newWindowsOcr()（ocr_win.go / 非 Windows 平台在 ocr_nowin.go 给报错桩）
   ├ model   → NewModelOcr(配置行, 提示词)
   └ off     → StubOcr{}
        ↓
三处出口 image_ocr / desktop_ocr / desktop_perceive 共用 resolveOcr，engine 字段报出真用了哪一只
```

两条裁定（都落在代码里，不只是文档）：

1. **绝不静默回落。** 选了 `windows` 却拿不到识别器（非 Windows 平台、或本机没装语言包），
   出口是 `misconfiguredOcr`：`Available=false`、`Recognize` 把原因原样带回去。
   回落本地等于「填了＝没填」，面板从此是摆设。
2. **报错不许带包名。** `winocr:` 前缀在包装层剥掉，工具输出只留给人读的那一句；
   构造原因必须原样回带（用户靠它分清「该装语言包」还是「该换档位」）。

## 4. 判据清单（跑批时逐条要见 `--- PASS`，见 SKIP 就不作数）

| 判据 | 住哪 | 钉什么 |
| --- | --- | --- |
| `TestOcrEngineOffersEveryTier` | `internal/config/aimgmt_ocr_tiers_test.go` | 档位清单**与次序**（名字不写条数，加一档不必改测），逐档写进去读回来 |
| `TestOcrSchemaTypesAndShowIf` | `internal/config/aimgmt_ocr_test.go` | 远程那两格只在 `model` 档露出（`windows` 档不许露） |
| `TestWindowsTierNeverSilentlyBecomesLocal` | `internal/engine/ocr_windows_tier_test.go` | 档位路由：只认引擎自报名字 |
| 上面那本 `ocr_win_fence_test.go` 五条 | `internal/engine/ocr_win_fence_test.go` | 包装层：失败不换引擎／原因不被盖／名字带语言／未就绪不回空／坐标不串 |
| `TestToBGRARewritesChannelOrder` 等 | `winocr/abi_contract_test.go` | 字节序与判定本体（不需要识别器在场） |
| `TestLiveRecognizesRealScreenshot` | `winocr/ocr_live_test.go` | 真识别：行召回下限 + 字准下限 0.5 |
| `TestWindowsTierDoesNotQueryModelConfigTable` 等三条 | `tool/nuphus/bind_windows_tier_test.go` | 工具层不查表／kind 逐字透传／三处出口同读数 |

包装层留了两处**只为可判定的接缝**（同 `classNameMismatch` 那一族的做法）：
`windowsOcrOf(engine, err)` 让「构造失败」这一支在任何机器上都能被喂错误验一遍；
`windowsBlocks(blocks)` 让坐标换算能直接吃一枚已知的非方形块。理由都是同一条：那两路在
装了识别器的机器上走不到，不拆开就只能靠「换一台机器」，那种验证不算证据。

## 5. 实测读数（2026-10-28，本机）

同一把尺：真浏览器渲染的 1920×1080 桌面截图 + 逐行字形盒真值（`internal/engine/onnx/testdata/`），
≥12px 的行 10 行。

| 引擎 | 行召回 | 字准 | 备注 |
| --- | --- | --- | --- |
| 本地 `paddle-ocr-onnx`（PP-OCRv4） | 10/10 | **0.921** | `TestOcrRecognizeEndToEndUsesShippedSizes`，同档真值裁基线 0.915 |
| 系统自带 `windows/zh-Hans-CN` | 10/10 | **0.754** | `MOWEN_WINOCR_E2E_LIVE=1`，单边上限 10000，11 块 |

两者召回相同、字准差一成：系统 OCR 对中文小字是**形近替换**（数据→数奘、今日→缺字、侧栏→仳栏），
本地 v4 主要丢的是空格与中点。这条读数是「默认档仍是 local」的直接依据；`windows` 档的价值在
零依赖与零下载，不在精度。

## 6. 台账：`scratch/winocrmut/run_all.py`（42 格 = 34 抓 + 8 对照，2026-10-28 全绿）

跑法与 `ocrpipemut` 同形：先 `drycheck` 核锚点唯一命中，再整本跑；判据被 skip 时整本作数
（`go test` 对 SKIP 返回 0，那会让每一格都「活下来」）。分组：
C1~C3 配置面、F1~F2 工厂、G1~G8 包装层、A1~A10 槽号、B1~B6 像素/HSTRING/防线、N1~N6 工具层与说明书。

三条**夹具局限**（已登记为对照，别误当覆盖）：

- 真值 11 行文字全在 y=138~303，所以「只伤下半屏」的改动（CTRL7 像素搬一半）量不出来；
  能伤到全图的写法（行列转置 B2）才判得红。
- 深字浅底近灰度，R==B 时把 `bgra8` 换成 `Rgba8` 逐像素相同；顺序那条判据住在 `toBGRA`
  的字节期望（B1），不靠这枚常数。
- 异步那一步 `hr == 0 && result != 0` 的两半条件等价（B4）：未就绪时 `GetResults` 回错误码
  且 result 保持 0，要判红得先让系统回一次 `S_OK + null`。

另有四枚槽号（`slotAsyncPutCompleted`/`slotAsyncGetCompleted`/`slotResultText`/`slotWordText`）
与五枚 IID（`iidOcrEngine`/`iidOcrResult`/`iidOcrLine`/`iidOcrWord`/`iidBuffer`）是**抄档**，
产品码一条都不经过（本包靠 `expectClass` 验名字，不调 QI）——CTRL3/4/5 钉的就是这件事。

## 7. 本轮刻意留手、等用户话的一条

`image_ocr` 出参里的 `available` 字段至今算的是 `ocr.Name() != "stub"`
（`internal/tool/nuphus/search.go:55`）。`windows`/`model` 档拿不到引擎时名字是 `misconfigured`，
于是它照旧报 `available=true`，而同一条结果其实是整条失败——这与「可用性必须各自如实报出」
那条口径相反。一行就能改成 `ocr.Available()`，但那是上一批（OCR 引擎配置）留下的既有缺陷，
不在本轮被点名的范围内，故未动。
