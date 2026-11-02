package web

import (
	"os"
	"path/filepath"
	"testing"
)

// 档案缺失时必须返回 nil：审核通过会真的打开招聘页提交表单，
// 回落到示例身份等于拿假数据去投递，比「本轮跳过」更糟。
func TestLoadApplyCandidateMissingFileReturnsNil(t *testing.T) {
	// 缺文件这一支的病因必须为空：「无候选人配置，请去配」那句指路文案只对着这一种成立。
	c, cause := loadApplyCandidate(t.TempDir())
	if cause != "" {
		t.Fatalf("文件不存在时不该给出病因（它会被画成「档案不能用」）：%q", cause)
	}
	if c != nil {
		t.Fatalf("缺少 candidate.json 时应返回 nil，实际=%+v", c)
	}
}

// 有档案时按 <rootDir>/applypilot/candidate.json 读出（路径形状与 rootlayout 登记一致）。
func TestLoadApplyCandidateReadsConfiguredFile(t *testing.T) {
	dir := t.TempDir()
	apDir := filepath.Join(dir, "applypilot")
	if err := os.MkdirAll(apDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"id":"real","name":"张三","skills":["Go"]}`
	if err := os.WriteFile(filepath.Join(apDir, "candidate.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, cause := loadApplyCandidate(dir)
	if cause != "" {
		t.Fatalf("能用的档案却带着病因：%q", cause)
	}
	if c == nil {
		t.Fatal("有 candidate.json 时不应返回 nil")
	}
	if c.ID != "real" || c.Name != "张三" || len(c.Skills) != 1 || c.Skills[0] != "Go" {
		t.Fatalf("档案读取不对：%+v", c)
	}
}

// id 为空视作未配置（流水线以 id 定位去重，空 id 会让所有记录撞成同一条）。
func TestLoadApplyCandidateEmptyIDReturnsNil(t *testing.T) {
	dir := t.TempDir()
	apDir := filepath.Join(dir, "applypilot")
	if err := os.MkdirAll(apDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apDir, "candidate.json"), []byte(`{"name":"无 id"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, cause := loadApplyCandidate(dir); c != nil || cause == "" {
		t.Fatalf("id 为空时应回 nil 并点名「缺 id」，实际 c=%+v cause=%q", c, cause)
	}
}
