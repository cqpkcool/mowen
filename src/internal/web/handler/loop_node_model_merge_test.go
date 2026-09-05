package handler

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestMergeModelJSONKeepKey 验证节点模型配置的合并语义：
// 前端出口一律脱敏（apiKey 为掩码串 + apiKeySet 标志），编辑时「留空不修改」，
// 因此合并必须保留基座里的明文 apiKey，否则用户改一次温度就会丢密钥、模型调用随即鉴权失败。
func TestMergeModelJSONKeepKey(t *testing.T) {
	const plainKey = "sk-abcdefghijklmnop"
	base := `{"provider":"openai","model":"gpt-4","apiKey":"` + plainKey + `","temperature":0.2}`

	cases := []struct {
		name     string
		base     string
		incoming string
		wantKey  string
	}{
		// 前端改温度但不动密钥 → 不回传 apiKey，应保留明文。
		{name: "missing apiKey keeps base", base: base, incoming: `{"temperature":0.9}`, wantKey: plainKey},
		// 显式空串（「留空不修改」占位）→ 保留明文。
		{name: "empty apiKey keeps base", base: base, incoming: `{"temperature":0.9,"apiKey":""}`, wantKey: plainKey},
		// 前端把脱敏掩码串原样回传 → 视为未修改，保留明文。
		{name: "masked apiKey keeps base", base: base, incoming: `{"apiKey":"sk-a****mnop"}`, wantKey: plainKey},
		// 用户主动填了新密钥 → 覆盖。
		{name: "new apiKey overrides", base: base, incoming: `{"apiKey":"sk-NEWKEY1234567890"}`, wantKey: "sk-NEWKEY1234567890"},
		// 未传 / 空对象 → 原样返回基座。
		{name: "empty incoming returns base", base: base, incoming: "{}", wantKey: plainKey},
		{name: "blank incoming returns base", base: base, incoming: "", wantKey: plainKey},
		// 基座为空（worker 也没配模型）→ 直接用传入值。
		{name: "empty base uses incoming", base: "", incoming: `{"model":"m","apiKey":"sk-BRANDNEW1234567"}`, wantKey: "sk-BRANDNEW1234567"},
	}

	for _, c := range cases {
		got := mergeModelJSONKeepKey(c.base, c.incoming)
		o := jsonx.ParseObject(got)
		if o == nil {
			t.Fatalf("%s: result not a JSON object: %q", c.name, got)
		}
		if key := o.Str("apiKey"); key != c.wantKey {
			t.Fatalf("%s: apiKey=%q want %q (full=%s)", c.name, key, c.wantKey, got)
		}
	}

	// 叠加语义：传入的其它字段生效，基座未提及的字段保留，密钥不受影响。
	o := jsonx.ParseObject(mergeModelJSONKeepKey(base, `{"temperature":0.9}`))
	if o == nil {
		t.Fatal("merge result not a JSON object")
	}
	if o.Float("temperature") != 0.9 {
		t.Fatalf("temperature not merged: %v", o)
	}
	if o.Str("model") != "gpt-4" {
		t.Fatalf("base model lost: %v", o)
	}
	if o.Str("apiKey") != plainKey {
		t.Fatalf("plain apiKey lost after merge: %v", o)
	}
}

// TestEmptyJSON JSON 空值判定（""/空白/"{}" 均视为未提供，用于节点配置继承判定）。
func TestEmptyJSON(t *testing.T) {
	for _, s := range []string{"", "   ", "{}", ` {} `} {
		if !emptyJSON(s) {
			t.Fatalf("emptyJSON(%q) = false, want true", s)
		}
	}
	for _, s := range []string{`{"a":1}`, `{"window":10}`} {
		if emptyJSON(s) {
			t.Fatalf("emptyJSON(%q) = true, want false", s)
		}
	}
}
