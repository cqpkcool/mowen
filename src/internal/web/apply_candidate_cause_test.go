package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
)

// TestLoadApplyCandidate_UnusableFileNamesCause 钉住「这份档案为什么不能用」的四种形状各说各话：
// 缺文件＝真的没配（病因留空，文案指路去配）；目录顶替/权限坏＝读不出来；坏 JSON＝解析失败；缺 id＝不能用。
// 压成一句 nil 的话，面板对每一种都说「无候选人配置，请去配 candidate.json」，
// 用户会去重写那份其实存在的档案（口径②：降级必须点名）。
func TestLoadApplyCandidate_UnusableFileNamesCause(t *testing.T) {
	// ① 真的没配：文件不存在 ⇒ (nil, "")，让「无候选人配置」那句去指路。
	missing := t.TempDir()
	if c, cause := loadApplyCandidate(missing); c != nil || cause != "" {
		t.Fatalf("缺文件应当是「没配」：candidate=%v cause=%q", c, cause)
	}
	// rootDir 为空同理不编病因。
	if c, cause := loadApplyCandidate(""); c != nil || cause != "" {
		t.Fatalf("rootDir 为空不该给出病因：candidate=%v cause=%q", c, cause)
	}

	dir := filepath.Join(missing, common.ApplyPilotDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "candidate.json")

	// ② 文件在、读不出来：拿目录顶替那个路径，ReadFile 必回非 IsNotExist 的错误。
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if c, cause := loadApplyCandidate(missing); c != nil || cause == "" {
		t.Fatalf("读不出来必须给病因（现在被说成「没配」）：candidate=%v cause=%q", c, cause)
	}
	if !strings.Contains(loadApplyCandidateMustCause(t, missing), "读不出来") {
		t.Fatalf("病因没点名是「读不出来」：%q", loadApplyCandidateMustCause(t, missing))
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}

	// ③ 坏 JSON：必须说「解析失败」，不许与缺文件同形。
	if err := os.WriteFile(p, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	cause := loadApplyCandidateMustCause(t, missing)
	if !strings.Contains(cause, "解析失败") {
		t.Fatalf("坏 JSON 的病因没点名：%q", cause)
	}

	// ④ 解析得过但没有 id：这是「不能用」，不是「没配」。
	if err := os.WriteFile(p, []byte(`{"name":"张三"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cause = loadApplyCandidateMustCause(t, missing)
	if !strings.Contains(cause, "id") {
		t.Fatalf("缺 id 的病因没点名：%q", cause)
	}

	// ⑤ 正对照：一份能用回档案、病因必须为空，否则「不能用」这句会常年挂在摘要上。
	if err := os.WriteFile(p, []byte(`{"id":"c1","name":"张三"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, cause := loadApplyCandidate(missing)
	if c == nil || c.ID != "c1" || cause != "" {
		t.Fatalf("能用的档案被拒或病因非空：candidate=%v cause=%q", c, cause)
	}
}

// loadApplyCandidateMustCause 取病因并当场要求它非空（非空才谈得上「点名」）。
func loadApplyCandidateMustCause(t *testing.T, rootDir string) string {
	t.Helper()
	_, cause := loadApplyCandidate(rootDir)
	if cause == "" {
		t.Fatal("这一支该给出病因，却回了空病因（等于还是「没配」）")
	}
	return cause
}
