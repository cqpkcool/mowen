package impl

import (
	"strings"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/reviewer/services"
)

// fakeConvDao 仅实现评审范围测试需要的 ListChatLogByTasks；其余方法由内嵌的
// IConversationDao 接口（nil）提升，测试不会调用，调用即 panic（fail fast）。
//
// 评审内容已改为「按任务链聚合」（需求 8.4），buildMessages 走 ListChatLogByTasks；
// 单 task 场景等价于传一个元素的链，故这里直接返回全部 rows。
type fakeConvDao struct {
	daosvc.IConversationDao
	rows []*daosvc.MessageRow
}

func (f *fakeConvDao) ListChatLogByTasks(sessionID string, taskIDs []string) ([]*daosvc.MessageRow, error) {
	return f.rows, nil
}

// TestBuildMessages_ScopeExcludesToolNoticeError 验证评审范围约束（需求七）：
// buildMessages 只把 user+assistant 纳入评审上下文，排除 tool/notice/error。
func TestBuildMessages_ScopeExcludesToolNoticeError(t *testing.T) {
	rows := []*daosvc.MessageRow{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi there"},
		{Role: "tool", Content: "ZZTOOLMARKER 已创建 src/x.go，共 10 行"},
		{Role: "notice", Content: "ZZNOTICEMARKER 重试中"},
		{Role: "error", Content: "ZZERRORMARKER 调用失败"},
	}
	ag := &DefaultReviewerAgent{
		reviewer: &model.Reviewer{SystemPrompt: "你是评审委员。"},
		convDao:  &fakeConvDao{rows: rows},
	}
	ctx := &services.ReviewerContext{SessionID: "s1", TaskID: "t1"}
	msgs := ag.buildMessages(ctx)

	var roles []string
	for _, m := range msgs {
		roles = append(roles, m.Role)
	}

	// 严禁纳入 tool/notice/error
	for _, bad := range []string{"tool", "notice", "error"} {
		for _, r := range roles {
			if r == bad {
				t.Fatalf("buildMessages 不应纳入 role=%s，实际 roles=%v", bad, roles)
			}
		}
	}

	// 必须纳入 user + assistant
	hasUser, hasAssistant := false, false
	for _, r := range roles {
		if r == "user" {
			hasUser = true
		}
		if r == "assistant" {
			hasAssistant = true
		}
	}
	if !hasUser || !hasAssistant {
		t.Fatalf("buildMessages 必须纳入 user+assistant，实际 roles=%v", roles)
	}

	// 末条应为 buildReviewPrompt 的 user 消息，且标题体现「员工回答问题的消息」
	last := msgs[len(msgs)-1]
	if last.Role != "user" {
		t.Fatalf("末条应为 prompt(user)，实际 %s", last.Role)
	}
	if !strings.Contains(last.Content, "员工本轮回答") {
		t.Fatalf("prompt 标题应含『员工本轮回答』，实际：%s", last.Content)
	}
}

// TestBuildMessages_ChainAggregationWithActorLabels 验证需求 8.4/8.2：
// 评审内容 = 整条任务链，且每条提问消息都带发起者角色名（我 / 评审员 XXX），
// prompt 里还要给出任务链结构，让评审员分清「原始需求」与「某位委员的反馈」。
func TestBuildMessages_ChainAggregationWithActorLabels(t *testing.T) {
	rows := []*daosvc.MessageRow{
		{TaskID: "task-1", Role: "user", Content: "做个太阳系动画"},
		{TaskID: "task-1", Role: "assistant", Content: "已生成 index.html"},
		{TaskID: "task-2", Role: "user", Content: "动画掉帧，请修"},
		{TaskID: "task-2", Role: "assistant", Content: "已改为 rAF 重绘"},
		{TaskID: "task-3", Role: "user", Content: "移动端布局错位"},
		{TaskID: "task-3", Role: "assistant", Content: "已加响应式布局"},
	}
	ag := &DefaultReviewerAgent{
		reviewer: &model.Reviewer{SystemPrompt: "你是评审委员。"},
		convDao:  &fakeConvDao{rows: rows},
	}
	ctx := &services.ReviewerContext{
		SessionID:  "s1",
		TaskID:     "task-3",
		RootTaskID: "task-1",
		Chain: []services.ChainTask{
			{ID: "task-1", Source: "user", SourceName: "我"},
			{ID: "task-2", Source: "reviewer", SourceName: "性能官"},
			{ID: "task-3", Source: "reviewer", SourceName: "体验官"},
		},
	}
	msgs := ag.buildMessages(ctx)

	// 1) 整链消息全部纳入（system 人设 + 6 条会话消息 + prompt = 8 条）
	if len(msgs) != 8 {
		t.Fatalf("整链应纳入 system 人设 + 6 条会话消息 + 1 条 prompt，实际 %d 条", len(msgs))
	}
	joined := ""
	for _, m := range msgs {
		joined += m.Content + "\n"
	}
	// 2) 原始需求与历史修订都在评审内容里（不再只看到最新一条）
	for _, must := range []string{"做个太阳系动画", "动画掉帧，请修", "移动端布局错位"} {
		if !strings.Contains(joined, must) {
			t.Fatalf("评审内容缺失链上消息 %q，实际：%s", must, joined)
		}
	}
	// 3) 提问消息带角色名前缀，区分「我」与「评审员 XXX」
	if !strings.Contains(joined, "[我] 做个太阳系动画") {
		t.Fatalf("根任务提问应标注 [我]，实际：%s", joined)
	}
	if !strings.Contains(joined, "[评审员 性能官] 动画掉帧，请修") {
		t.Fatalf("评审反馈提问应标注 [评审员 性能官]，实际：%s", joined)
	}
	// 4) prompt 给出任务链结构与本轮待验收标记
	last := msgs[len(msgs)-1]
	for _, must := range []string{"第 1 环 task task-1（我）", "第 2 环 task task-2（评审员 性能官）", "本轮待验收"} {
		if !strings.Contains(last.Content, must) {
			t.Fatalf("prompt 应含 %q，实际：%s", must, last.Content)
		}
	}
}

// TestBuildMessages_PureDialogueIncludesUserAndAssistant 纯对话 task（无 tool/notice/error）只保留 user+assistant。
func TestBuildMessages_PureDialogueIncludesUserAndAssistant(t *testing.T) {
	rows := []*daosvc.MessageRow{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "你好，我是 AI 员工。"},
	}
	ag := &DefaultReviewerAgent{
		reviewer: &model.Reviewer{SystemPrompt: "你是评审委员。"},
		convDao:  &fakeConvDao{rows: rows},
	}
	ctx := &services.ReviewerContext{SessionID: "s1", TaskID: "t1"}
	msgs := ag.buildMessages(ctx)
	for _, m := range msgs {
		if m.Role == "tool" || m.Role == "notice" || m.Role == "error" {
			t.Fatalf("纯对话 task 不应出现非 user/assistant 角色，实际 %s", m.Role)
		}
	}
}
