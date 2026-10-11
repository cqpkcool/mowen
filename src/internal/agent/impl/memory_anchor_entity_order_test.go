package impl

// 本文件钉的是「锚点块的内容从哪儿来」这条依赖，而不是它的文案。
//
// 起因是一次真实的静默回归：把注入顺序从「召回 → 锚点」改成「锚点 → 召回」（为了让越稳定的块
// 越靠前、前缀缓存才可能命中）之后，锚点块里的「## 关键实体」整节消失了。
// 消失的原因不在新代码里，而在旧代码的顺序里：e.entities 是 loadArchive 的产物，而 loadArchive
// 只在 recallBlock 里被调用 —— 锚点块一直是在**蹭召回块顺带加载的结果**。
// 顺序一换，蹭不到了。编译过、其余测试过、日志照打「召回 2 条」，只有真事实没了。
//
// 所以这里钉三条，三条都必须能单独把上面那个改动判红：
//   ① 会话的**第一次**注入，锚点块就该带上副仓里的实体（不靠任何前置轮次暖场）；
//   ② 召回整体关掉时，锚点块仍要拿到实体（证明加载点不挂在「召回」这条支路上）；
//   ③ 实体只能来自副仓：提问与上下文里都不出现这个串，出现即假阳性。

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// fenceEntity 一个只存在于副仓原文里的地址:端口。
// 它既不写进 messages，也不写进提问，因此「模型看没看到它」等价于「副仓有没有被并进锚点块」。
const fenceEntity = "127.0.0.1:7799"

// recallOnlyOffConfig 只关召回，锚点与用户记忆保持默认（用来证明加载点不寄生在召回支路上）。
type recallOnlyOffConfig struct{ config.ConfigService }

func (o *recallOnlyOffConfig) ContextRecallEnabled() bool { return false }

// anchorWithEntityRound 铺一次「副仓里有一条含 fenceEntity 的工具原文」的会话，然后跑一轮真实注入。
//
// 工具原文走的是真 execTool（含真 clip 与真 ExtractEntities），不是手搓的 ArchiveDoc：
// 手搓会把「实体抽取 → entities 列 → 锚点块」这条真链整段绕开，那条链正是本次要证的。
func anchorWithEntityRound(t *testing.T, tag string) (*amnesiaFixture, []model.ChatMessage, *agentsvc.AgentRequest) {
	t.Helper()
	fx := newAmnesiaFixture(t, tag)
	// 一段够长、必被 clip 的输出，实体埋在中段。
	full := "[error] 连接失败\n[error] 目标地址 " + fenceEntity + "，端口 7799\n" +
		buildLogOutput(4000, fenceEntity)
	fx.runTool("run_terminal_cmd", `{"command":"npm test"}`, full, 2000)

	// 关键：喂进注入漏斗的上下文里**不许**出现 fenceEntity。
	msgs := []model.ChatMessage{
		model.SystemMessage("你是一个本地助手"),
		model.UserMessage("刚才那个报错连不上的是哪个服务？"),
	}
	if strings.Contains(joinedMessages(msgs), fenceEntity) {
		t.Fatalf("夹具本身就把实体放进了上下文，本用例失去判别力")
	}
	// 副仓里确实有它（否则是「读不到」而不是「没并进来」，两条判据要分清）。
	rows, err := fx.f.Conversations.ListArchive(fx.sid, 0)
	if err != nil || len(rows) == 0 {
		t.Fatalf("副仓应有 1 条归档，实际 %d 条 / err=%v", len(rows), err)
	}
	if !strings.Contains(rows[0].Entities, "7799") {
		t.Fatalf("副仓的 entities 列里没有端口实体，实际=%q——抽取环节就没成，后面三条断言都无意义", rows[0].Entities)
	}
	req := &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{Config: "{}"},
		Session: &daosvc.WorkerSession{ID: fx.sid},
		Model:   config.DefaultModelConfig(),
		Mode:    "assistant",
	}
	return fx, msgs, req
}

// assertAnchorCarriesArchiveEntity 共用判据：锚点块必须带上那条只存在于副仓里的实体。
func assertAnchorCarriesArchiveEntity(t *testing.T, label string, a *DefaultAgent, req *agentsvc.AgentRequest, msgs []model.ChatMessage) {
	t.Helper()
	cr, err := a.buildChatRequest(req, "", msgs, nil)
	if err != nil {
		t.Fatalf("%s：buildChatRequest 报错 %v", label, err)
	}
	anchor := anchorBlockOf(cr)
	if anchor == "" {
		t.Fatalf("%s：锚点块根本没被注入——「每次模型调用都注入」这条承诺已经不成立", label)
	}
	if !strings.Contains(anchor, "## 关键实体") {
		t.Fatalf("%s：锚点块没有「## 关键实体」这一节——副仓的实体没被并进会话缓存。\n"+
			"这就是那类静默回归的形状：加载寄生在别的块的构造顺序上，顺序一变整节就没了。\n锚点块=\n%s", label, anchor)
	}
	if !strings.Contains(anchor, fenceEntity) {
		t.Fatalf("%s：锚点块的关键实体里没有 %q，实际=\n%s", label, fenceEntity, anchor)
	}
	if !strings.Contains(joinedMessages(cr.Messages), fenceEntity) {
		t.Fatalf("%s：实体进了锚点块却没进整份请求（不可能，除非读数被后续步骤改写）", label)
	}
}

// TestAnchorEntitiesDoNotDependOnRecallOrder 判据①③：首轮注入即带实体，且实体只可能来自副仓。
func TestAnchorEntitiesDoNotDependOnRecallOrder(t *testing.T) {
	fx, msgs, req := anchorWithEntityRound(t, "order-anchor")
	assertAnchorCarriesArchiveEntity(t, "默认配置", fx.a, req, msgs)

	// 同一会话再跑一轮，必须还带着（缓存不能被第二轮清掉实体）。
	cr2, err := fx.a.buildChatRequest(req, "", append(append([]model.ChatMessage{}, msgs...),
		model.AssistantMessage("看看依赖", nil),
		model.UserMessage("再说一遍那个地址")), nil)
	if err != nil {
		t.Fatalf("第二轮 buildChatRequest 报错 %v", err)
	}
	if !strings.Contains(anchorBlockOf(cr2), fenceEntity) {
		t.Fatalf("第二轮锚点块丢了实体，实际=\n%s", anchorBlockOf(cr2))
	}
}

// TestAnchorEntitiesSurviveRecallOff 判据②：召回关掉，锚点块照样拿到副仓实体。
//
// 这一条才是真正封死「把 loadArchive 塞回 recallBlock 里」的：召回一关，寄生就暴露出来。
func TestAnchorEntitiesSurviveRecallOff(t *testing.T) {
	fx, msgs, req := anchorWithEntityRound(t, "order-norecall")
	off := &recallOnlyOffConfig{fx.a.config}
	if !off.ContextAnchorEnabled() {
		t.Fatalf("夹具配置里锚点应默认开启")
	}
	a := NewDefaultAgent(off, fx.f.Conversations, fx.mem, &secretRegistry{outputs: map[string]string{}})
	a.dbg = common.NewDebugLog(false, t.TempDir())
	assertAnchorCarriesArchiveEntity(t, "关闭召回", a, req, msgs)

	// 反向确认：召回确实被关掉了（否则这一条与上一条没有区别，对照组失去意义）。
	cr, err := a.buildChatRequest(req, "", msgs, nil)
	if err != nil {
		t.Fatalf("buildChatRequest 报错 %v", err)
	}
	if recallBlockOf(cr) != "" {
		t.Fatalf("关闭召回后仍注入了召回块——对照组其实没关上")
	}
}
