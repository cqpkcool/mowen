// Package impl 对应 Java com.mowen.chatroom.debug.internal：探针与扩展的具体实现。
package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/debug/model"
)

// baseProbe 以嵌入方式提供与 Java DebugProbe 默认方法等价的实现，
// 各探针嵌入后仅需补上 Run（必要时也可覆盖 Name/Description/Kind/ArgHint/Meta）。
type baseProbe struct {
	name    string
	desc    string
	kind    model.Kind
	argHint string
}

func (b baseProbe) Name() string        { return b.name }
func (b baseProbe) Description() string  { return b.desc }
func (b baseProbe) Kind() model.Kind     { return b.kind }
func (b baseProbe) ArgHint() string      { return b.argHint }

func (b baseProbe) Meta() model.DebugProbeMeta {
	return model.NewMeta(b.name, b.desc, b.kind, b.argHint)
}

// isBlank 等价于 Java String.isBlank()：trim 后为空。
func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}
