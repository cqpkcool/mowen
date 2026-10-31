package nuphus

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// modelConfigs 远程 OCR 那一档用来按 id 取回「模型配置」那一行的 DAO。
//
// 为什么是包级变量而不是 ToolContext 字段：nuphus 的 42 条工具由 defs 表批量构造，
// 构造期拿不到 DAO（tool.Create 里 nuphus.Register 不收参数，且各组测试也在直接用 Tools()）。
// 这里开一条 Bind 口，装配处填一次；nil（纯文件冒烟、无库单测）时按「取不到那一行」如实报错。
var modelConfigs daosvc.IModelConfigDao

// BindModelConfigs 注入模型配置 DAO（在 Register 之前由 tool.Create 调用一次）。
func BindModelConfigs(d daosvc.IModelConfigDao) { modelConfigs = d }

// resolveOcr 按「全局配置 → 图像与 OCR」那三格解析出本次调用要用的 OCR 引擎。
//
// 档位不需要远程配置时（本机那几档与关闭）不碰 DAO，因此无数据库的
// 调用场景行为不变；只有显式选了 model 才需要那一行模型配置，查不到就报错。
// 三处 OCR 消费者（image_ocr / desktop_perceive / desktop_ocr）都经这一个入口，
// 所以「切了远程就三处一起切」不会出现半截。
func resolveOcr(ctx *services.ToolContext) engine.OcrEngine {
	var cfg config.ConfigService
	if ctx != nil {
		cfg = ctx.Config()
	}
	if cfg == nil {
		return engine.NewOcrEngine()
	}
	return engine.NewOcrEngineFor(ocrSelection(cfg))
}

// ocrSelection 把配置三格（档位 / 模型配置 id / 任务提示词）汇成 engine.OcrSelection。
//
// 档位不是 model 时不必查表（local 与 off 都不碰远程），直接给轻量输入。
// 档位是 model 时，id 查不到那一行、DAO 没绑定、那一行不完整，一律写进 MissingReason，
// 由工厂换成「如实报错」的占位引擎——绝不静默改用本地，否则用户填了等于没填。
func ocrSelection(cfg config.ConfigService) engine.OcrSelection {
	kind := strings.TrimSpace(cfg.OcrEngineKind())
	if kind != "model" {
		return engine.OcrSelection{Kind: kind}
	}
	sel := engine.OcrSelection{Kind: kind, Prompt: cfg.OcrTaskPrompt()}
	id := strings.TrimSpace(cfg.OcrModelConfigId())
	switch {
	case id == "":
		sel.MissingReason = "未选定远程 OCR 用的模型配置（全局配置 → 图像与 OCR）"
	case modelConfigs == nil:
		sel.MissingReason = fmt.Sprintf("模型配置表不可用，取不到 id=%s 那一行", id)
	default:
		row, err := modelConfigs.FindByID(id)
		switch {
		case err != nil:
			sel.MissingReason = fmt.Sprintf("读取模型配置 id=%s 失败: %v", id, err)
		case row == nil:
			sel.MissingReason = fmt.Sprintf("模型配置 id=%s 那一行已不存在（被删除或 id 写错）", id)
		default:
			sel.ModelConfig = row.ToModelConfig()
		}
	}
	return sel
}
