# YOLO 工具族：检测 / 标注 / 数据集 / 训练

> 本文是这个工具族的**实现文档**（不是需求稿）。功能 ↔ 代码的索引仍以
> `docs/project-function-map.md` §6 那一行为准；本文负责说清每一枚工具的参数语义、
> 内部契约、失败时说什么，以及哪些结论今天**没有**真机证据。

## 1. 它是什么、和 `desktop_perceive` 是什么关系

`desktop_perceive`（nuphus）里的图标检测与这一族共用**同一套推理通道**
（`engine/onnx/yolo_onnx.go` 那条 cgo 路径 + `engine.DetectSession` 抽象），
区别只在输入与出口：

- `desktop_perceive`：吃整屏截图、只认单类 `icon`、结果并进感知回执，调用方是桌面自动化。
- 本族：吃任意图片、类名与阈值来自模型元数据与参数，输出是一份可直接消费的框清单，
  并且把「标注 → 数据集 → 训练」这三步补齐。

两族都不在工具被调用时联网、不下载权重；默认模型缺席时如实报「没有找到现役的模型」，
而不是悄悄换成别的东西。

## 2. 分层（三层，各管一段）

| 层 | 包 | 职责 |
|---|---|---|
| 解码 / NMS / 元数据解析 | `src/internal/engine/detect.go` | **无 cgo**：`DecodeDetections` 把 `(1,C,N)` 输出解成框，`NMSDetections` 做按类别的 NMS，`ParseYoloClassNames` / `ParseYoloExportSize` 从 Ultralytics 写进 ONNX 的元数据里读类名与 imgsz |
| 推理会话 | `src/internal/engine/onnx/yolo_detect_session.go` | **cgo**：`YoloDetectSession` 打开 ONNX、按模型真实的输入/输出名跑推理；类名与输入尺寸由元数据驱动，不再写死单类 640 |
| 工具编排 | `src/internal/tool/impl/yolo_*.go` | 路径解析（沙箱）、标注格式、数据集划分、起 Python 训练、结果信封 |

工厂登记在 `src/internal/tool/factory.go`（`NewYolo*Tool` 四行，组名 `yolo`）。
非 cgo 构建里 `engine.NewDetectSession` 返回一句「当前构建不含本地 YOLO 推理」，
所以工具照样注册、调用时如实报不可用 —— 不静默消失。

## 3. 四枚工具

### 3.1 `yolo_detect`

- 参数：`image_path`（必填）、`model_path`、`conf_threshold`（默认 0.25）、
  `nms_iou`（默认 0.45）、`output_path`（可选，落一张画好框的预览图）。
- 回执：`image/width/height/engine/model/class_names/conf_threshold/nms_iou/count/detections`，
  每个框给 `label/class_id/confidence/x/y/w/h/center_x/center_y`（**原图像素**，可直接裁图或点击）。
- `ReadOnly=false` **是刻意的**：给了 `output_path` 就会写盘，而工具的只读声明是静态的、
  不随参数变。宁可让它在 ask/plan 模式下不可用，也不让一个「只读」工具偷偷写文件。

### 3.2 `yolo_annotate`

- 输入：`images`（数组）或 `images_dir`（二选一）；`output_dir` 必填。
- 产出：`<output_dir>/labels/<stem>.txt`（YOLO 五字段，归一化）、`<output_dir>/preview/<stem>.jpg`
  （画好框的预览）、`<output_dir>/classes.txt`；`copy_images`（默认 true）时把源图复制进
  `<output_dir>/images/`，于是输出目录可以直接喂给 `yolo_dataset`。
- 两条标注来源：模型自动检测，与 `manual_boxes`（绝对像素）。**一张图只要给了手工框就整张以手工框为准**
  —— 标注的含义就是「人改过的那份是最终答案」，不是两份框叠在一起。
- 防静默错误：手工框指向不在本次清单里的图片 → 报错（否则用户看到的是模型结果，却以为自己的标注已生效）；
  给了 `classes` 就是「以这份类目表为准」，模型或手工框出现表外类名 → 报错，不悄悄追加。

### 3.3 `yolo_dataset`

- 输入：`images_dir` + `output_dir`（必填），`labels_dir`（可选），`classes`（可选），`val_ratio`（默认 0.2）。
- 标注目录缺省依次试 `<images_dir>/../labels` 与 `<images_dir>/labels`；两处都没有 → 报错。
- 三道检查：
  1. **配对**：图与 txt 必须同名同 stem，缺一半的样本不进入数据集，并逐条进 `skipped`；
  2. **类目**：标注里出现类目表外的 `class_id` → 报错（训练器读到会崩，而崩之前已经跑了半轮）；
     标注行本身也校验（5 个字段、id 非负整数、数值在 [0,1]，否则提示「原图像素坐标要除以宽高」）；
  3. **输出目录必须为空**：混进上一次的数据集里会让训练悄悄吃掉旧样本。
- 划分按**文件名哈希**（FNV-1a），不是洗牌切前 N%：洗牌会让同一张图这轮在 train、下轮在 val，
  训练集与验证集互相泄题而日志里看不出来。边界：`val_ratio<=0` 全给 train；哈希不给 val 时
  至少挪一张过去；train 为空时挪一张回来（训练器拿到空 train 会直接退出）。
- 产出 `images/{train,val}`、`labels/{train,val}` 与 `data.yaml`（`path` 是数据集根的绝对路径，
  `train`/`val` 是相对路径，类名一律用单引号并转义内部单引号 —— 中文、冒号、井号在 YAML 里各有含义）。

### 3.4 `yolo_train`

- 输入：`dataset_dir` 或 `data_yaml`（二选一），`model`（默认 `yolo11n.pt`；带路径分隔符时按工作区路径解析），
  `epochs`（50）/`imgsz`（640）/`batch`（8）/`device`/`project`（默认 `<数据集根>/runs`）/`name`（默认 `train`）/`python`。
- **必须真训**：这一条真的起 Python、真的落 `best.pt`。环境缺 Ultralytics 时如实报错并给出
  `python -m pip install ultralytics`，不做「看起来成功」的桩。
- Python 定位顺序：参数 → `MOWEN_PYTHON` → PATH 里的 `python`/`python3`/`py`。
  预检用 `python -c "import ultralytics"` 取版本号，失败就把 stderr 尾巴带回去。
- 训练脚本落盘到 `<project>/.yolo-run/train_runner.py`，参数写进同目录 `train_config.json`，
  由脚本读 JSON 后调 `model.train(...)`：配置里有 Windows 路径与中文类名，塞进命令行要过两层引号，
  文件 + JSON 只有一层。子进程走 `runCmdCtx`（NoConsole、WaitDelay、用户点「停止」即终止）。
- **落盘目录只认脚本打印的 `YOLO_SAVE_DIR=` 标记**（其次 Ultralytics 的 `Results saved to ...`，
  最后才退回 `<project>/<name>`）：重名时 Ultralytics 会自己加后缀（`train2`），按参数猜路径会指到上一次训练上。
- 指标只读 `results.csv` 最后一行里跨版本稳定的四列：`precision`/`recall`/`map50`/`map50_95`
  （外加 epoch）；loss 列名改过几轮，不摊出去。
- 失败回 `{ok:false, error, python, data, project, name, log_tail}` 而不是 Go error：
  训练失败是「这次没训成」这个结果，调用方需要读到日志尾巴。

## 4. 模型来源与元数据

- 默认模型是现役的图标检测模型 `icon_detect.onnx`（单类 `icon`，YOLO11m 导出，
  Ultralytics 8.3.70）。查找顺序与 `engine.DefaultDetectModelPath` 一致；
  找不到时报出模型文件名与可放置的目录，不静默换模型。
- 传 `model_path` 就用自定义 `.onnx`；类名、输入尺寸、输入/输出名全部从模型读：
  `ParseYoloClassNames` 读 Ultralytics 写进元数据的 `names`，`ParseYoloExportSize` 读 `imgsz`
  （`imgsz` 是 `[h,w]`，函数返回 `w,h`），张量维度兜底。
- 类名与通道数对不上时（通道数 ∉ {n+4, n+5}）宁可清空类名回落 `class_<id>`，也不编名字。
- 输出布局只认 Ultralytics 默认的 candidate-major；遇到 `channels >= count` 会明确拒绝并提示重新导出，
  不猜一个翻转后的布局去硬解。
- **权重不入仓**：`.mowen/` 在 `.gitignore` 里，交付包也不带模型。默认模型的身份由两格围栏现读：
  `src/internal/engine/onnx/yolo_model_fence_test.go`（文件名与放置位置）与
  `src/internal/engine/onnx/yolo_model_metadata_fence_test.go`（sha256 + 输入/输出名、通道数、类名表）；
  换模型必须同批更新那张登记表。

## 5. 标注格式契约

每行 `class_id cx cy w h`，五个字段、空白分隔、`cx/cy/w/h` 是**除以宽高后的归一化值**；
空文件表示这张图没有目标（负样本），训练器认这一种写法。`classes.txt` 一行一个类名、索引即 `class_id`。

## 6. 注册与前端分组

- Go 侧：`factory.go` 注册四枚，组名 `yolo`（`YoloToolGroup`）。
- 角色预设工具域：`src/internal/web/handler/role_preset_tool_catalog.go` 新增 `yolo` 域与 `yolo_` 前缀；
  围栏 `TestPresetToolDomainCoversRegistry` 要求每颗可见工具都能归域。
- 前端四张标签表都加了「目标检测与训练」：能力自检 `13-capability-selftest.js`、模型表
  `14-model-table-config.js`、工具树 `14c-cap-tool-tree.js`、画布工具分组 `01-state-palette-entry.js`；
  工具树里它是「检索与感知」大类下的一个**细分组**（不是新大类）。
  三张表的中文标签一致性由 `static_word_group_fence_test.go` 钉着。

## 7. 判据与怎么跑

```
go test ./src/internal/engine/           -count=1   # 解码/NMS/元数据解析（无 cgo）
go test ./src/internal/engine/onnx/      -count=1   # 真模型会话：类名、输入尺寸、闭包幂等（需 cgo + 模型）
go test ./src/internal/tool/impl/ -run Yolo -count=1 # 工具层 19 条行为
go test ./src/internal/tool/impl/ -run TestYoloDetectWithRealModel -count=1 -v # 真模型跑工具层全链（见下）
go test ./src/internal/web/ -run 'TestStaticWordGroupLabelRatchet|TestStaticWordGroupHasChineseLabelInEveryPanel' -count=1
go test ./src/internal/web/handler/ -run TestPresetToolDomain -count=1
```

`engine/onnx` 那几条吃的是**真模型**（`icon_detect.onnx`），模型缺席时跳过而不是拿桩冒充。
`TestYoloDetectWithRealModel` 把真模型再走一遍工具层：JSON 信封的键、`count` 与 `detections` 长度一致、
框落在画面内、`class_names` 非空、预览图真的落盘（阈值压到 0.01，合成图上没有真图标时也能走到解码那一段）；
本机 2026-10-30 跑通。其余工具层用例不依赖模型文件，用手工框与夹具走完整条标注/数据集链路。

## 8. 今天没有证据的部分（如实记）

- **真训练没有端到端跑过**：本机 Python 3.11 环境未安装 `ultralytics`。`yolo_train` 的
  「缺依赖时如实报错」有测试覆盖，「装好之后真训一轮并回指标」只有代码路径与脚本本身，
  没有真机读数。要补这一格：`python -m pip install ultralytics` 之后用 `yolo_dataset` 的产物跑一次。
- 预览图上的类名标签用 `golang.org/x/image/font/basicfont`（7x13 位图字体），**不支持中文**：
  中文类名会画成方框。框线本身不受影响；标注结果以 txt 为准。
- 标注/数据集的「目录递归」是刻意的：`images_dir` 只扫一层，不做递归。
