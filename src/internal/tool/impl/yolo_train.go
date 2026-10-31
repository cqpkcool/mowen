package impl

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── yolo_train

// yoloTrainTool 用 Ultralytics 在本机真跑一次训练。
//
// 为什么不是一个「提交训练任务」的桩：训练的价值全在权重与指标上，桩只会给出一个
// 看起来成功、实际上没训的回执。所以这一条必须真的起 python、真的落 best.pt；
// 环境缺 Ultralytics 时如实报错并给安装命令，而不是悄悄跳过。
//
// 子进程走 runCmdCtx（与 ffmpeg 那族同一条出口）：NoConsole、WaitDelay、用户点「停止」即终止，
// 训练动辄几十分钟，没有停止通道等于把整个会话锁住。
type yoloTrainTool struct{ *services.BaseTool }

// NewYoloTrainTool YOLO 训练工具。
func NewYoloTrainTool() *yoloTrainTool {
	return &yoloTrainTool{BaseTool: services.NewBaseTool("yolo_train",
		"用 Ultralytics 在本机训练/微调 YOLO：读 data.yaml（由 yolo_dataset 生成），起 python 跑 train，"+
			"返回落盘目录、best.pt 路径与最后一轮的 mAP/精确率/召回率。需要本机 Python 环境装好 ultralytics"+
			"（没装会明确报错并给安装命令）。长耗时，可被用户「停止」中断。",
		false, YoloToolGroup,
		services.Schema(services.Obj(
			"dataset_dir", services.Str("数据集目录（含 data.yaml；与 data_yaml 二选一）"),
			"data_yaml", services.Str("直接指定 data.yaml 路径（与 dataset_dir 二选一）"),
			"model", services.Str("基础权重：模型名（如 yolo11n.pt，缺失时 Ultralytics 会自动下载）或工作区里的 .pt/.yaml 路径，默认 yolo11n.pt"),
			"epochs", services.Num("训练轮数，默认 50"),
			"imgsz", services.Num("训练图像尺寸，默认 640"),
			"batch", services.Num("批大小，默认 8"),
			"device", services.Str("设备（可选，如 0 / cpu；不传由 Ultralytics 自选）"),
			"project", services.Str("输出根目录（默认 <数据集目录>/runs；每次训练在其下新建一个子目录）"),
			"name", services.Str("本次训练的子目录名，默认 train（同名时自动加后缀，不覆盖旧结果）"),
			"python", services.Str("Python 解释器（可选；默认 MOWEN_PYTHON 环境变量，再默认 PATH 里的 python/python3/py）"),
		)))}
}

// yoloTrainScript 训练脚本的正文（写到 <project>/.yolo-run/train_runner.py）。
//
// 为什么落文件而不是 `python -c`：配置里有 Windows 路径与中文类名，塞进命令行要过两层引号
// （shell 一层、Windows 进程参数一层），那正是这个仓库里反复踩过的编码坑。文件 + JSON 只有一层。
const yoloTrainScript = `# 由 mowen yolo_train 生成：参数全部来自 argv[1] 指向的 JSON
import json
import sys


def main():
    from ultralytics import YOLO

    with open(sys.argv[1], "r", encoding="utf-8") as f:
        cfg = json.load(f)
    model = YOLO(cfg["model"])
    kwargs = {
        "data": cfg["data"],
        "epochs": cfg["epochs"],
        "imgsz": cfg["imgsz"],
        "batch": cfg["batch"],
        "project": cfg["project"],
        "name": cfg["name"],
        "exist_ok": False,
    }
    if cfg.get("device"):
        kwargs["device"] = cfg["device"]
    results = model.train(**kwargs)
    save_dir = getattr(results, "save_dir", None)
    # 这一行是调用方认目录的唯一凭证：Ultralytics 在重名时会自己加后缀（train2），
    # 调用方按 -name 猜路径就会指到上一次训练上。
    print("YOLO_SAVE_DIR=" + (str(save_dir) if save_dir else ""))


if __name__ == "__main__":
    main()
`

func (t *yoloTrainTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("缺少执行上下文（未绑定工作目录）")
	}
	rootAbs, yamlAbs, err := yoloResolveDataset(ctx, args)
	if err != nil {
		return "", err
	}
	python, err := yoloFindPython(ctx, args.Str("python"))
	if err != nil {
		return "", err
	}
	ver, err := yoloCheckUltralytics(ctx, python)
	if err != nil {
		return fmt.Sprintf("本机 Python 环境跑不了 Ultralytics 训练：%v\n"+
			"可先执行：%s -m pip install ultralytics", err, python), nil
	}

	epochs := args.IntOr("epochs", 50)
	imgsz := args.IntOr("imgsz", 640)
	batch := args.IntOr("batch", 8)
	if epochs <= 0 || imgsz <= 0 || batch <= 0 {
		return fmt.Sprintf("epochs/imgsz/batch 必须是正整数（实际 %d/%d/%d）", epochs, imgsz, batch), nil
	}
	modelArg := strings.TrimSpace(args.Str("model"))
	if modelArg == "" {
		modelArg = "yolo11n.pt"
	}
	if strings.ContainsAny(modelArg, `/\`) {
		abs, _, e := mediaResolveInput(ctx, modelArg)
		if e != nil {
			return "", e
		}
		modelArg = abs
	}

	projectRaw := strings.TrimSpace(args.Str("project"))
	if projectRaw == "" {
		projectRaw = filepath.Join(rootAbs, "runs")
	}
	projectAbs, projectRel, err := mediaResolveOutput(ctx, projectRaw, nil)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(args.Str("name"))
	if name == "" {
		name = "train"
	}
	runAbs := filepath.Join(projectAbs, ".yolo-run")
	if e := os.MkdirAll(runAbs, 0o755); e != nil {
		return fmt.Sprintf("创建运行目录失败（%s）：%s", ctx.Rel(runAbs), e), nil
	}
	scriptAbs := filepath.Join(runAbs, "train_runner.py")
	cfgAbs := filepath.Join(runAbs, "train_config.json")
	if e := os.WriteFile(scriptAbs, []byte(yoloTrainScript), 0o644); e != nil {
		return fmt.Sprintf("写训练脚本失败（%s）：%s", ctx.Rel(scriptAbs), e), nil
	}
	cfg := map[string]any{
		"data": yamlAbs, "model": modelArg, "epochs": epochs, "imgsz": imgsz,
		"batch": batch, "project": projectAbs, "name": name,
	}
	if d := strings.TrimSpace(args.Str("device")); d != "" {
		cfg["device"] = d
	}
	rawCfg, e := json.MarshalIndent(cfg, "", "  ")
	if e != nil {
		return "", fmt.Errorf("序列化训练配置失败: %w", e)
	}
	if e := os.WriteFile(cfgAbs, rawCfg, 0o644); e != nil {
		return fmt.Sprintf("写训练配置失败（%s）：%s", ctx.Rel(cfgAbs), e), nil
	}

	stdout, stderr, runErr := runCmdCtx(ctx, python, scriptAbs, cfgAbs)
	if runErr != nil {
		return jsonResult(map[string]any{
			"ok":       false,
			"error":    runErr.Error(),
			"python":   python,
			"data":     ctx.Rel(yamlAbs),
			"project":  projectRel,
			"name":     name,
			"log_tail": tailStr(stdout+"\n"+stderr, 2000),
		}), nil
	}

	saveDir := yoloParseSaveDir(stdout, projectAbs, name)
	metrics := yoloReadMetrics(filepath.Join(saveDir, "results.csv"))
	best := filepath.Join(saveDir, "weights", "best.pt")
	bestRel := ""
	if _, e := os.Stat(best); e == nil {
		bestRel = ctx.Rel(best)
	}
	return jsonResult(map[string]any{
		"ok":           true,
		"python":       python,
		"ultralytics":  ver,
		"data":         ctx.Rel(yamlAbs),
		"model":        modelArg,
		"epochs":       epochs,
		"imgsz":        imgsz,
		"batch":        batch,
		"device":       strings.TrimSpace(args.Str("device")),
		"save_dir":     ctx.Rel(saveDir),
		"best_weights": bestRel,
		"metrics":      metrics,
		"log_tail":     tailStr(stdout, 1500),
	}), nil
}

// yoloResolveDataset 定位数据集根与 data.yaml；两个参数都没给时把话说清楚。
func yoloResolveDataset(ctx *services.ToolContext, args jsonx.Object) (rootAbs, yamlAbs string, err error) {
	if raw := strings.TrimSpace(args.Str("data_yaml")); raw != "" {
		yamlAbs, _, err = mediaResolveInput(ctx, raw)
		if err != nil {
			return "", "", err
		}
		return filepath.Dir(yamlAbs), yamlAbs, nil
	}
	if raw := strings.TrimSpace(args.Str("dataset_dir")); raw != "" {
		rootAbs, _, err = mediaResolveInput(ctx, raw)
		if err != nil {
			return "", "", err
		}
		yamlAbs = filepath.Join(rootAbs, "data.yaml")
		if _, e := os.Stat(yamlAbs); e != nil {
			return "", "", fmt.Errorf("数据集目录里没有 data.yaml（%s）：请先跑 yolo_dataset，或用 data_yaml 直接指定", ctx.Rel(yamlAbs))
		}
		return rootAbs, yamlAbs, nil
	}
	return "", "", fmt.Errorf("请提供 dataset_dir 或 data_yaml")
}

// yoloFindPython 定位 Python 解释器：显式参数 → MOWEN_PYTHON → PATH 里的 python/python3/py。
//
// 显式参数里带分隔符的按工作区路径解析（沙箱内），否则当成命令名交给 PATH——
// 这样「传 C:\Python311\python.exe」与「传 python」两种写法都成立。
func yoloFindPython(ctx *services.ToolContext, raw string) (string, error) {
	for _, cand := range []string{strings.TrimSpace(raw), strings.TrimSpace(os.Getenv("MOWEN_PYTHON"))} {
		if cand == "" {
			continue
		}
		if strings.ContainsAny(cand, `/\`) {
			abs, _, err := mediaResolveInput(ctx, cand)
			if err != nil {
				return "", err
			}
			return abs, nil
		}
		if p, err := exec.LookPath(cand); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("找不到 Python 解释器 %q（可传绝对路径，或设 MOWEN_PYTHON 环境变量）", cand)
	}
	for _, name := range []string{"python", "python3", "py"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("PATH 里没有 python/python3/py：请安装 Python 3.9+ 并把解释器路径传给 python 参数（或设 MOWEN_PYTHON）")
}

// yoloCheckUltralytics 预检 ultralytics 是否可导入，返回版本号。
func yoloCheckUltralytics(tc *services.ToolContext, python string) (string, error) {
	stdout, stderr, err := runCmdCtx(tc, python, "-c",
		"import ultralytics, sys; sys.stdout.write(ultralytics.__version__)")
	if err != nil {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = err.Error()
		}
		return "", fmt.Errorf("导入 ultralytics 失败：%s", tailStr(detail, 500))
	}
	return strings.TrimSpace(stdout), nil
}

// yoloParseSaveDir 从训练输出里认出本次落盘目录。
//
// 三级：脚本打印的 YOLO_SAVE_DIR 标记（唯一权威）→ Ultralytics 自己那句
// "Results saved to ..." → 退回 <project>/<name>。第三级只在前两级都没出现时用，
// 而那时训练其实已经成功了（脚本退出码 0），所以宁可给一个可能不准的目录也不报失败。
func yoloParseSaveDir(stdout, project, name string) string {
	const marker = "YOLO_SAVE_DIR="
	lines := strings.Split(stdout, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, marker) {
			if p := strings.TrimSpace(strings.TrimPrefix(line, marker)); p != "" {
				return p
			}
		}
	}
	const saved = "Results saved to "
	for i := len(lines) - 1; i >= 0; i-- {
		if idx := strings.Index(lines[i], saved); idx >= 0 {
			if p := strings.TrimSpace(lines[i][idx+len(saved):]); p != "" {
				return p
			}
		}
	}
	return filepath.Join(project, name)
}

// yoloReadMetrics 读 results.csv 的最后一行，取出四列常用指标。
//
// 只取这四列而不是把整行摊出去：列名随版本变（box/cls/dfl loss 三列的写法改过几轮），
// 而 mAP50 / mAP50-95 / precision / recall 是这张表里跨版本稳定的那几格。
func yoloReadMetrics(path string) map[string]any {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) < 2 {
		return nil
	}
	head := rows[0]
	last := rows[len(rows)-1]
	col := map[string]int{}
	for i, h := range head {
		col[strings.TrimSpace(h)] = i
	}
	get := func(key string) any {
		i, ok := col[key]
		if !ok || i >= len(last) {
			return nil
		}
		v := strings.TrimSpace(last[i])
		if v == "" {
			return nil
		}
		fv, e := strconv.ParseFloat(v, 64)
		if e != nil {
			return nil
		}
		return roundF(float32(fv), 5)
	}
	out := map[string]any{
		"epoch":       get("epoch"),
		"precision":   get("metrics/precision(B)"),
		"recall":      get("metrics/recall(B)"),
		"map50":       get("metrics/mAP50(B)"),
		"map50_95":    get("metrics/mAP50-95(B)"),
		"source_file": filepath.Base(path),
	}
	return out
}
