//go:build cgo

package nuphus

import (
	"fmt"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func TestImageOcrFunctionCalling(t *testing.T) {
	args := jsonx.ParseObject(`{"path":"F:/Program/onnx-models/00018069.jpg"}`)
	out, err := imageOcr(args, services.Of("."))
	if err != nil {
		t.Fatalf("image_ocr 调用失败: %v", err)
	}
	fmt.Println("=== image_ocr 输出 ===")
	fmt.Println(out)
	if !contains(out, "blocks") {
		t.Fatalf("image_ocr 输出缺少 blocks 字段: %s", out)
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
