package services_test

import (
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	toolsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wechat"
)

// wechatToolMap 把 3 个微信工具按名索引，供受控 LoopSession.ToolStep 真正执行。
type wechatToolMap map[string]toolsvc.Tool

// scriptedWechatLS 受控 LoopSession：用调用次数驱动「微信自动回复」画布所需的固定序列：
//   - #1 起草节点：返回纯文本草稿（无工具调用）
//   - #2 安全闸门(judge) 的 eval 会话：返回 {"pass":true}
//   - #3 发送节点：产出 wechat_send_message 工具调用
//     （eval 会话与主会话在 fake agent 下是同一对象，见 engine_canvas_matrix_test.go:86 的注释）
//
// ToolStep 把模型产出的工具调用真正分派给微信工具执行——这正是「画布 → 模型产出 toolcall →
// tools 节点执行 → Client.Send」整条链路能否走通的断言点。
type scriptedWechatLS struct {
	tools wechatToolMap
	n     int
}

func (s *scriptedWechatLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.n++
	switch s.n {
	case 1:
		return &model.ChatResponse{Content: "您好，现货有货，马上为您安排。"}, nil
	case 2: // judge 的 eval 会话
		return &model.ChatResponse{Content: `{"pass":true}`}, nil
	case 3: // 发送节点：产出 wechat_send_message 工具调用
		return &model.ChatResponse{
			Content: "",
			ToolCalls: []model.ToolCall{{
				ID:        "c1",
				Name:      "wechat_send_message",
				Arguments: `{"peer_id":"peerA","text":"您好，现货有货，马上为您安排。"}`,
			}},
		}, nil
	default:
		return &model.ChatResponse{Content: "done"}, nil
	}
}

func (s *scriptedWechatLS) ToolStep(calls []model.ToolCall) (bool, string, error) {
	for _, c := range calls {
		t, ok := s.tools[c.Name]
		if !ok {
			return false, "", nil
		}
		args := jsonx.ParseObject(c.Arguments)
		_, _ = t.Execute(args, nil)
	}
	return false, "", nil
}

func (s *scriptedWechatLS) SessionID() string { return "sess-wechat" }
func (s *scriptedWechatLS) Close()            {}

type wechatFakeAgent struct{ ls agentsvc.LoopSession }

func (a *wechatFakeAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sid string) (agentsvc.LoopSession, error) {
	return a.ls, nil
}

// TestEngineWechatReplyEndToEnd 端到端验证「微信 1:1 自动回复」完整链路：
// 预 seeds wechat-reply 画布 → 引擎按图驱动 → 模型起草 → 安全闸门判 pass → 发送节点产出
// wechat_send_message 工具调用 → tools 节点真正执行该工具 → Client.Send 被调用。
//
// 与 wechat 包的单元测试互补：单元测证明「adapter 触发 RunForWorker」「工具↔client 接线」；
// 本测证明中间一段「画布执行 → 模型 toolcall → tools 节点执行发送」在真实引擎下能跑通。
func TestEngineWechatReplyEndToEnd(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-wechat"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "wechat-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}

	// 预 seeds wechat-reply 画布（引擎会复用，不再 auto-seed 成 standard）。
	if err := loopdao.SeedAgentLoopOfType(db, wid, loopdao.LoopTypeWechatReply, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	// mock 微信 client + 真实微信工具注册（工具会在 ToolStep 里真正调用 Client.Send）。
	cli := wechat.NewMockClient(wechat.Config{Mode: "mock", AutoSend: true})
	ls := &scriptedWechatLS{tools: wechatToolMap{
		"wechat_send_message":  wechat.NewSendTool(cli),
		"wechat_read_messages": wechat.NewReadTool(cli),
		"wechat_get_history":   wechat.NewHistoryTool(cli),
	}}

	agent := &wechatFakeAgent{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "agent", ModelConfig: "{}"}
	workers := &fakeWorkers{w: w}
	sessions := &fakeSessions{}

	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	eng := loopsvc.NewEngine(loopsvc.Deps{
		Agent: agent, Workers: workers, Sessions: sessions,
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, loopsvc.DefaultParams())

	// 模拟 adapter 构造的 userText（含 peer_id 与「调用 wechat_send_message 发送」指令）。
	userText := "[微信客户 张三（peer_id: peerA）发来新消息]\n客户: 有现货吗？\n" +
		"请据此起草回复，并通过 wechat_send_message 工具（peer_id=peerA）发送给该客户。"

	run, err := eng.RunForWorker(wid, userText, "", loopsvc.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker error: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 run 完成(done)，实际=%s err=%s", run.Status, run.ErrorMsg)
	}

	// 关键断言：wechat_send_message 工具真正调用了 Client.Send。
	recs := cli.SentRecords()
	if len(recs) != 1 {
		t.Fatalf("期望发送 1 条，实际 %d 条: %+v", len(recs), recs)
	}
	if recs[0].PeerID != "peerA" {
		t.Fatalf("发送 peer_id 应为 peerA，实际 %q", recs[0].PeerID)
	}
	if !strings.Contains(recs[0].Text, "现货") {
		t.Fatalf("发送正文应含起草内容，实际 %q", recs[0].Text)
	}
}
