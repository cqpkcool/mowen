//go:build cgo

package nuphus

import (
	"fmt"
	"os"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func TestImageOcrFunctionCalling(t *testing.T) {
	// 路径守卫会拒绝工作目录之外的文件（这是预期安全行为，见 resolveInputFile），
	// 所以用仓内 e2e 截图（相对包目录）；该文件由 e2e 套件生成，缺失时跳过。
	const img = "../../../e2e/.run/verify_frontend_diag.png"
	if _, err := os.Stat(img); err != nil {
		t.Skipf("测试图片不存在（先跑一次 e2e 生成），跳过：%v", err)
	}
	args := jsonx.ParseObject(`{"path":"` + img + `"}`)
	out, err := imageOcr(args, services.Of("."))
	if err != nil {
		t.Fatalf("image_ocr 调用失败: %v", err)
	}
	fmt.Println("=== image_ocr 输出 ===")
	fmt.Println(out)
	if !contains(out, "blocks") {
		t.Fatalf("image_ocr 输出缺少 blocks 字段: %s", out)
	}
	if !contains(out, `"available":true`) {
		t.Fatalf("本地 OCR 引擎应可用（模型就绪时工厂不得降级到桩）: %s", out)
	}
}

func TestSemanticSearchFunctionCalling(t *testing.T) {
	// 用内联 texts 测试（无需索引文件）；bge 模型缺失时应当优雅返回 available=false。
	args := jsonx.ParseObject(`{
		"query": "如何重置画布",
		"texts": [
			{"id":"a","text":"重置画布会清空所有节点与边，请在弹窗中确认。"},
			{"id":"b","text":"今天天气晴朗，适合外出散步。"},
			{"id":"c","text":"节点编辑表单必须包含该节点的详细功能描述。"}
		]
	}`)
	out, err := semanticSearch(args, services.Of("."))
	if err != nil {
		t.Fatalf("semantic_search 调用失败: %v", err)
	}
	fmt.Println("=== semantic_search 输出 ===")
	fmt.Println(out)
	if !contains(out, "available") {
		t.Fatalf("semantic_search 输出缺少 available 字段: %s", out)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
