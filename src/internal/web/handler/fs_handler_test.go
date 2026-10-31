package handler

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// stubConfig 用于 fs_handler 路径解析测试的轻量配置桩。
type stubConfig struct {
	workspace string
	rootDir   string
}

func (c *stubConfig) RootDir() string                       { return c.rootDir }
func (c *stubConfig) DBPath() string                        { return "" }
func (c *stubConfig) McpDir() string                        { return "" }
func (c *stubConfig) SkillsDir() string                     { return "" }
func (c *stubConfig) Workspace() string                     { return c.workspace }
func (c *stubConfig) WorkDir() string                       { return common.WorkDirOf(c.rootDir) }
func (c *stubConfig) UploadsDir() string                    { return common.UploadsDirOf(c.rootDir) }
func (c *stubConfig) Host() string                          { return "" }
func (c *stubConfig) Port() int                             { return 0 }
func (c *stubConfig) DebugLogEnabled() bool                 { return false }
func (c *stubConfig) MaxLoopRounds() int                    { return 0 }
func (c *stubConfig) ModelRetryCount() int                  { return 0 }
func (c *stubConfig) ModelRetryBackoffMs() int              { return 0 }
func (c *stubConfig) SummaryPolicy() config.SummaryPolicy   { return config.SummaryPolicy{} }
func (c *stubConfig) LoopThreshold() int                    { return 0 }
func (c *stubConfig) StagnationThreshold() int              { return 0 }
func (c *stubConfig) ToolOutputLimit() int                  { return 0 }
func (c *stubConfig) ToolOutputMiddleRatio() int            { return 60 }
func (c *stubConfig) DoomLoopThreshold() int                { return 3 }
func (c *stubConfig) DoomLoopAction() string                { return "warn" }
func (c *stubConfig) EventOutputLimit() int                 { return 0 }
func (c *stubConfig) AttachTextCap() int                    { return 0 }
func (c *stubConfig) StagnationFeedback() bool              { return false }
func (c *stubConfig) StagnationFeedbackAt() int             { return 0 }
func (c *stubConfig) DefaultMode() string                   { return "" }
func (c *stubConfig) WeChatEnabled() bool                   { return false }
func (c *stubConfig) WeChatMode() string                    { return "mock" }
func (c *stubConfig) WeChatPollIntervalMs() int             { return 3000 }
func (c *stubConfig) WeChatDryRun() bool                    { return false }
func (c *stubConfig) WeChatMaxHistory() int                 { return 10 }
func (c *stubConfig) WeChatAutoSend() bool                  { return true }
func (c *stubConfig) WeChatTargetWorkerId() string          { return "" }
func (c *stubConfig) DevEnvPaths() map[string]string        { return map[string]string{} }
func (c *stubConfig) OcrEngineKind() string                 { return "local" }
func (c *stubConfig) OcrModelConfigId() string              { return "" }
func (c *stubConfig) OcrTaskPrompt() string                 { return "" }
func (c *stubConfig) ResumeMaxWaitMs() int                  { return 0 }
func (c *stubConfig) ResumePollMs() float64                 { return 0 }
func (c *stubConfig) QueueMaxPerSession() int               { return 0 }
func (c *stubConfig) QueueEvictIdleMs() int64               { return 0 }
func (c *stubConfig) SseIdleMs() int64                      { return 0 }
func (c *stubConfig) WireIdleMs() int64                     { return 0 }
func (c *stubConfig) ContextCharBudget() int                { return 0 }
func (c *stubConfig) ContextTokenBudget() int               { return 0 }
func (c *stubConfig) ContextMaxTokens() int                 { return 0 }
func (c *stubConfig) ContextHeadProtect() int               { return 0 }
func (c *stubConfig) ContextTailRatio() int                 { return 0 }
func (c *stubConfig) ContextToolResultMaxChars() int        { return 0 }
func (c *stubConfig) ContextCompactTriggerPercent() float64 { return 0.85 }
func (c *stubConfig) ContextCompactMode() string            { return "fullreplace" }
func (c *stubConfig) ContextEnforcement() string            { return "clip" }
func (c *stubConfig) ContextCompactSummarizerBudget() int   { return 0 }
func (c *stubConfig) ContextArchiveEnabled() bool           { return true }
func (c *stubConfig) ContextArchiveMaxRows() int            { return 2000 }
func (c *stubConfig) ContextArchiveMaxBytes() int           { return 2000000 }
func (c *stubConfig) ContextRecallEnabled() bool            { return true }
func (c *stubConfig) ContextRecallMaxItems() int            { return 6 }
func (c *stubConfig) ContextRecallMaxTokens() int           { return 4000 }
func (c *stubConfig) ContextRecallSnippetChars() int        { return 900 }
func (c *stubConfig) ContextAnchorEnabled() bool            { return true }
func (c *stubConfig) ContextUserMemoryEnabled() bool        { return true }
func (c *stubConfig) ContextPruneProtectTurns() int         { return 2 }
func (c *stubConfig) ContextPruneMinChars() int             { return 1500 }
func (c *stubConfig) ContextPruneMinGainTokens() int        { return 20000 }
func (c *stubConfig) ContextSummaryMinKeepRate() float64    { return 0.7 }
func (c *stubConfig) LoopTimeLimitMs() int64                { return 48 * 60 * 60 * 1000 }
func (c *stubConfig) LoopMaxModelCalls() int                { return 20000 }
func (c *stubConfig) LoopMaxNodeExecs() int                 { return 0 }
func (c *stubConfig) E2EMaxIterations() int                 { return 12 }
func (c *stubConfig) ToolReadFileMaxLines() int             { return 0 }
func (c *stubConfig) ToolReadFileMaxLineLen() int           { return 0 }
func (c *stubConfig) SkillMaxNameLen() int                  { return 0 }
func (c *stubConfig) SkillMaxDescLen() int                  { return 0 }
func (c *stubConfig) WorkerDefaults() jsonx.Object          { return jsonx.NewObject() }
func (c *stubConfig) AllConfig() jsonx.Object               { return jsonx.NewObject() }
func (c *stubConfig) UpdateConfig(jsonx.Object)             {}

func TestResolveBrowsePath(t *testing.T) {
	ws := mustTempDir(t)
	defer os.RemoveAll(ws)

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("无法获取 home 目录: %v", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Skipf("无法获取 cwd: %v", err)
	}

	// 一个位于 workspace 之外、且非系统/凭据目录的普通目录，用于验证
	// worker 工作目录选择器仍可浏览 workspace 之外的项目目录（平衡模型）。
	other := mustTempDir(t)
	defer os.RemoveAll(other)

	h := &FsHandler{config: &stubConfig{workspace: ws}}

	cases := []struct {
		name    string
		raw     string
		wantErr bool
		wantHas string // 期望解析结果包含的字符串（路径前缀/特征）
	}{
		{"空路径返回 workspace", "", false, ws},
		{"相对子目录", "src", false, filepath.Join(ws, "src")},
		{"相对路径带 .", "./docs", false, filepath.Join(ws, "docs")},
		{"相对路径穿越被拒绝", "../escape", true, ""},
		{"绝对路径在 workspace 内", ws + string(filepath.Separator) + "sub", false, filepath.Join(ws, "sub")},
		{"绝对路径在 home 内", filepath.Join(home, "Documents"), false, home},
		{"绝对路径在 cwd 内", cwd, false, cwd},
		{"绝对路径穿越到系统目录被拒绝", systemDir(t), true, ""},
		{"绝对凭据目录被拒绝", filepath.Join(home, ".ssh"), true, ""},
		// 平衡模型：workspace 之外的普通项目目录仍允许浏览，保证 worker 工作目录选择器可用。
		{"绝对路径在 workspace 外普通目录允许", other, false, other},
		{"workspace 内带 .. 的绝对路径", filepath.Join(ws, "sub", "..", "other"), false, filepath.Join(ws, "other")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := h.resolveBrowsePath(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望错误，实际得到 %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(got, tc.wantHas) {
				t.Fatalf("解析结果 %q 不包含 %q", got, tc.wantHas)
			}
		})
	}
}

func mustTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "mowen-fs-test-")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func systemDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return `C:\Windows`
	}
	return "/etc"
}
