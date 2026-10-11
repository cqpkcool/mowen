package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件盯 P0-6：「本轮这句有没有进上下文」的判据必须是**按本轮文本**，不能是「历史里存在任意 user 消息」。
//
// 为什么这两件事差得很远：会话侧的历史是从 messages 表读出来的，而「本轮提问先落库、再调模型」
// 是这套链路的既定契约 —— 落库一失败（会话行缺失、写错误被吞），历史里只剩**上一轮**那句 user，
// 存在性判据照样为真，于是这一句既不在库里也不在上下文里，模型答的是上一轮的问题，日志只有一行 Warn。
// 换句话说：存在性判据把「缺话」这个最贵的失效形态放过去了，而它自己看起来一直在工作。
//
// 两个读者必须用两把不同的尺，这也是本文件第二条测试钉住的东西：
//   - 会话启动那一步读的是**库里的历史**，本轮那句本该在里面 ⇒ 按文本核；
//   - ModelStep 里那一道是「上下文体里一个 user 角色都没有」的最后防线（压缩退化、历史异常），
//     它的职责只是保住 API 的最低要求，若也换成按文本核，画布交进来的任务文本会被注入两次。

// TestSessionBuildGuardIsPerTurn 会话启动的兜底要按本轮文本判断，且不许退回存在性判断。
func TestSessionBuildGuardIsPerTurn(t *testing.T) {
	src := readImplSource(t, "loop_session.go")
	body := implFuncBody(t, src, "func (a *DefaultAgent) NewLoopSession(")

	want := `if !historyCarriesUserTurn(history, req.UserText) {`
	if !strings.Contains(body, want) {
		t.Fatalf("NewLoopSession 的兜底判据不是按本轮文本（缺 %q）：落库一失败这句提问就静默不进上下文", want)
	}
	if strings.Contains(body, "hasUserMessage(history)") {
		t.Fatal("NewLoopSession 还在用存在性判据：老会话里任何一句 user 话都能让它误判「本轮这句已经在」")
	}
	// 补进去的必须是本轮原文，且只在判据不成立时补一次。
	if !strings.Contains(body, "history = append(history, model.UserMessage(req.UserText))") {
		t.Fatal("判据不成立时没有把本轮原文补进 history")
	}
	if n := strings.Count(body, "model.UserMessage(req.UserText)"); n != 1 {
		t.Fatalf("NewLoopSession 里补 user 消息的出口有 %d 处，期望 1（两处出口会让同一句话注入两遍）", n)
	}
}

// TestLastLineDefenseStaysExistenceBased 最后那道防线保持「整段上下文没有 user 角色才补」。
//
// 这条不是保守，是分工：那道防线的读者是 API 的硬性要求（没有 user 消息整轮判死），
// 换成按文本核会把画布路径的任务文本重复注入一遍——画布那条路径上 req.UserText 与节点注入的
// 文本本来就不是同一份字符串。
func TestLastLineDefenseStaysExistenceBased(t *testing.T) {
	src := readImplSource(t, "loop_session.go")
	body := implFuncBody(t, src, "func (s *loopSessionState) ModelStep(")

	if !strings.Contains(body, "!hasUserMessage(s.messages)") {
		t.Fatal("ModelStep 的最后防线不再是存在性判据：它只管「一个 user 角色都没有」，按文本核会双重注入画布任务文本")
	}
	if strings.Contains(body, "historyCarriesUserTurn(") {
		t.Fatal("ModelStep 里出现了按文本核的判据：那一道归会话启动，两道同尺必有一道说假话")
	}
}

// TestCanvasRunRequestCarriesNoUserText 画布那条路径的 req.UserText 必须仍是空的。
//
// 这条钉的是本回合改动引出来的一个耦合：会话启动的兜底「按本轮正文核」之所以不会把画布任务文本
// 注入两遍，唯一前提是画布的 AgentRequest 根本不填 UserText（任务文本由 nodes/model.go 经
// ctx.Task 注入，见那里对 UserPersisted 的分支）。一旦有人给画布也补上这个字段，
// 兜底与节点注入就会各来一遍，而两边都不会报错——模型只是收到两条一样的任务。
func TestCanvasRunRequestCarriesNoUserText(t *testing.T) {
	src := readImplSource(t, "../../loop/services/engine_run.go")
	i := strings.Index(src, "req := &agentsvc.AgentRequest{")
	if i < 0 {
		t.Fatal("engine_run.go 里找不到画布路径的 AgentRequest 构造：本围栏的定位需要更新")
	}
	end := strings.Index(src[i:], "\n}")
	if end < 0 {
		t.Fatal("AgentRequest 构造没封口")
	}
	lit := src[i : i+end+2]
	if strings.Contains(lit, "UserText:") {
		t.Fatal("画布路径开始填 req.UserText 了：会话兜底会按这句补一次、model 节点又注入 ctx.Task 一次，" +
			"同一份任务文本进上下文两遍。要么同时改掉 nodes/model.go 那一支，要么继续留空。")
	}
	if !strings.Contains(lit, "UserPersisted: opts.UserPersisted") {
		t.Fatal("画布路径不再透传 UserPersisted：model 节点那半边注入判据失去了输入")
	}
}

// TestHistoryCarriesUserTurnShapes 判据本体：各形单独判，一形杀一种退化。
func TestHistoryCarriesUserTurnShapes(t *testing.T) {
	user := model.UserMessage
	asst := func(s string) model.ChatMessage { return model.AssistantMessage(s, nil) }

	// 空历史：本轮那句显然不在。
	if historyCarriesUserTurn(nil, "改 README") {
		t.Fatal("空历史判成「已经有本轮这句」")
	}
	// 最后一条 user 就是本轮那句（正常路径：已落库）。
	h := []model.ChatMessage{user("上一问"), asst("答"), user("改 README")}
	if !historyCarriesUserTurn(h, "  改 README  ") {
		t.Fatal("本轮那句已在历史里却判成缺失（首尾空白不该影响判定）")
	}
	// 空白在**历史那侧**：输入框提交的那句常带尾随换行，落库按原样存，于是库里那句是 "改 README\n"。
	// 与上一条形方向相反，各自单独杀一种退化（只剥入参 / 只剥正文）——G4 变异实测：
	// 缺了这一形时「正文不 trim」照绿，因为前一形的历史侧本来就没有空白。
	hTrim := []model.ChatMessage{user("上一问"), asst("答"), user("改 README\n")}
	if !historyCarriesUserTurn(hTrim, "改 README") {
		t.Fatal("历史里那句带尾随换行就判成缺失：会给同一问补出第二条 user 消息")
	}
	// 本轮那句缺失，但历史里有**别的** user 消息 —— 这一形正是 P0-6 的病灶。
	h2 := []model.ChatMessage{user("上一问"), asst("答")}
	if historyCarriesUserTurn(h2, "改 README") {
		t.Fatal("历史里只有上一轮那句，却判成「本轮这句已在」：这就是静默缺话的入口")
	}
	// 同一句在更早的位置出现过、本轮这条没落库：按「最后一条 user」核，仍判缺失。
	// 取这个口径的理由写在函数注释里（宁可重复也别缺话，且重复的是同一串文本，模型无从分辨）。
	h3 := []model.ChatMessage{user("继续"), asst("答"), user("换个话题"), asst("答")}
	if historyCarriesUserTurn(h3, "继续") {
		t.Fatal("本轮这句只出现在更早的位置，判据应当认缺失")
	}
	// 空提问不参与「缺失」判定：调用点自己有 TrimSpace 守卫，这一形钉的是「别把空串当缺失补进上下文」
	// ——补了也没有内容，却会让 ModelStep 那道存在性防线误以为已经有 user 角色。
	if !historyCarriesUserTurn(h2, "   ") {
		t.Fatal("空提问被判成缺失：会把一个空 user 消息补进上下文")
	}
}
