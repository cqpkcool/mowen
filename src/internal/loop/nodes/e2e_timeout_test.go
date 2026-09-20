package nodes

import (
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/e2erun"
)

// TestE2ESpecTimeoutMs E2E 跑测上限可由节点 WorkConfigJSON.timeoutMs 覆盖，其余情况回落默认。
// 复杂产物需要比默认更长的跑测时间，否则 spec 永远跑不完并被当成「跳过」静默放行。
func TestE2ESpecTimeoutMs(t *testing.T) {
	def := e2erun.DefaultSpecTimeoutMs
	cases := []struct {
		name string
		node *loopdao.LoopNode
		want int
	}{
		{"nil 节点回落默认", nil, def},
		{"未配 workConfig", &loopdao.LoopNode{}, def},
		{"workConfig 无该键", &loopdao.LoopNode{WorkConfigJSON: `{"tools":{"disabled":["x"]}}`}, def},
		{"值非正数视为未配置", &loopdao.LoopNode{WorkConfigJSON: `{"timeoutMs":0}`}, def},
		{"非法 JSON 回落默认", &loopdao.LoopNode{WorkConfigJSON: `{`}, def},
		{"节点级覆盖生效", &loopdao.LoopNode{WorkConfigJSON: `{"timeoutMs":300000}`}, 300000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := e2eSpecTimeoutMs(c.node); got != c.want {
				t.Fatalf("e2eSpecTimeoutMs=%d，期望 %d", got, c.want)
			}
		})
	}
}
