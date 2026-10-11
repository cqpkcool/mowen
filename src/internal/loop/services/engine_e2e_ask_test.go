package services_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/e2erun"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// e2eAskLS 受控会话：只区分「e2e 节点在问我要 spec」与「别的节点在正常生成」。
//
// 刻意**不落盘**——收到 write_file 只记录、不写文件。于是第二次进 e2e 节点时 spec 仍不在盘上，
// 必然走 specAskAllowance 的 skipped 收尾：整条链只经过 ask 阶段与画布交接，不会起真实浏览器
// （run 阶段「按执行结果判定」由 nodes 包单测与 e2e_detail_panel 套件覆盖）。
type e2eAskLS struct {
	stubCompact
	seq    []string // 有序调用日志（进程内顺序；DB 按 started_at 排，假会话快到会并列）
	paths  []string // tools 节点每次收到的 write_file 路径，与 seq 里的 tool: 同序
	toolNs []string // tools 节点每次收到的工具名
	plain  int
}

// e2eAskPathRe 从 e2e 提示词里取出「模型必须写到的绝对路径」。假会话按它回一个 write_file，
// 演的就是「模型照指示交付」，而不是测试自己挑一个路径喂进去。
var e2eAskPathRe = regexp.MustCompile("把测试脚本写到文件：(.+?)（CommonJS")

func (s *e2eAskLS) ModelStep(userText string) (*model.ChatResponse, error) {
	if m := e2eAskPathRe.FindStringSubmatch(userText); m != nil {
		s.seq = append(s.seq, "model:e2e-ask")
		return &model.ChatResponse{Content: "按指定路径交付 spec",
			ToolCalls: []model.ToolCall{fileWriteCall(m[1])}}, nil
	}
	s.plain++
	s.seq = append(s.seq, "model:plain#"+strconv.Itoa(s.plain))
	if s.plain == 1 {
		// 第一轮先产出文件，让 A 闸门（零产物）放行；用 .txt 免得去起静态服务。
		return &model.ChatResponse{Content: "先写产出",
			ToolCalls: []model.ToolCall{fileWriteCall("notes.txt")}}, nil
	}
	return &model.ChatResponse{Content: "已完成"}, nil
}

func fileWriteCall(path string) model.ToolCall {
	b, _ := json.Marshal(map[string]string{"file_path": path, "content": "module.exports = async function () {};"})
	return model.ToolCall{ID: "call-" + strconv.Itoa(len(path)), Name: "write_file", Arguments: string(b)}
}

func (s *e2eAskLS) ToolStep(calls []model.ToolCall) (bool, string, error) {
	for _, c := range calls {
		var a struct {
			FilePath string `json:"file_path"`
		}
		_ = json.Unmarshal([]byte(c.Arguments), &a)
		s.seq = append(s.seq, "tool:"+c.Name)
		s.toolNs = append(s.toolNs, c.Name)
		s.paths = append(s.paths, a.FilePath)
	}
	return false, "", nil
}

func (s *e2eAskLS) SessionID() string { return "sess-e2e-ask" }
func (s *e2eAskLS) Close()            {}

// newE2ECanvasEngine 用**出厂 e2e-test 画布**搭引擎（与 newSeededCanvasEngine 同法：只换工厂类型，
// 不自己拼理想化的小图——要测的就是用户看到的那张画布把交接走不走得通）。
// 会话形参取接口而非具体桩：同一条画布下要演多种模型行为（配合交 spec / 纯问答 / 见回炉文案就补文件）。
func newE2ECanvasEngine(t *testing.T, ls agentsvc.LoopSession) (
	eng *services.Engine, nodeOf func(typ string) *loopdao.LoopNode,
	runsOf func(runID, nodeID string) []*loopdao.LoopNodeRun,
) {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-e2e-ask"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "e2e-ask", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedAgentLoopOfType(db, wid, loopdao.LoopTypeE2ETest, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	eng = services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())
	return eng,
		func(typ string) *loopdao.LoopNode {
			ns, err := n.ListByWorker(wid)
			if err != nil {
				t.Fatal(err)
			}
			for _, nd := range ns {
				if nd.Type == typ {
					return nd
				}
			}
			return nil
		},
		func(runID, nodeID string) []*loopdao.LoopNodeRun {
			list, err := rn.ListByRun(runID)
			if err != nil {
				t.Fatal(err)
			}
			var out []*loopdao.LoopNodeRun
			for _, nr := range list {
				if nr.NodeID == nodeID {
					out = append(out, nr)
				}
			}
			return out
		}
}

// fakeEnvTriple 把环境闸门（P0）的三件套指到临时目录里：ProbeEnv 只 os.Stat，
// 于是「有浏览器」这个前提被钉死，测试不再随本机是否装 Chrome 而变绿/变红。
func fakeEnvTriple(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	chrome := filepath.Join(dir, "chrome")
	mod := filepath.Join(dir, "playwright-core")
	for _, p := range []string{node, chrome} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOWEN_NODE", node)
	t.Setenv("MOWEN_CHROME", chrome)
	t.Setenv("MOWEN_PLAYWRIGHT_MODULE", mod)
}

// TestE2EAskPhaseHandsSpecWriteToCanvasToolsNode 引擎级钉住「谁写 spec」：
// e2e 节点 ask 阶段要来的工具调用必须由画布上的 [执行工具] 节点收到并执行，顺序是
// 「e2e 先要 → tools 后执行」。
//
// 为什么这一条不能在 nodes 包单测里省掉：单测只证明 e2e 把调用放进了共享槽位，
// 而「槽位 → 分支选边 → tools 真的执行」是引擎与出厂画布共同决定的。旧实现把 ToolStep 藏在
// e2e 节点内部、监听器传 NOOP，写盘既不落 node_run 也不发轨迹帧——「E2E 什么都没干」就是这么来的；
// 那时画布上同样「一切正常」，所以必须由跑真图的真引擎来守这道门。
func TestE2EAskPhaseHandsSpecWriteToCanvasToolsNode(t *testing.T) {
	fakeEnvTriple(t)

	ls := &e2eAskLS{}
	eng, nodeOf, runsOf := newE2ECanvasEngine(t, ls)

	run, err := eng.RunForWorker("w-e2e-ask", "写一个页面并测它", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s / %s（调用序列 %v）", run.Status, run.ErrorMsg, ls.seq)
	}
	specPath, err := e2erun.SpecPath(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	// ① 交接真的发生：tools 节点执行过「模型为 spec 交付的那个绝对路径」。
	gotSpec := false
	for _, p := range ls.paths {
		if filepath.Clean(p) == filepath.Clean(specPath) {
			gotSpec = true
		}
	}
	if !gotSpec {
		t.Fatalf("[执行工具] 节点从未收到 spec 落盘调用：paths=%v want=%s（序列 %v）", ls.paths, specPath, ls.seq)
	}

	// ② 方向：先「e2e 要」再「tools 执行」。反过来才说明节点内自己跑完了。
	askIdx := -1
	for i, s := range ls.seq {
		if s == "model:e2e-ask" {
			askIdx = i
			break
		}
	}
	if askIdx < 0 {
		t.Fatalf("e2e 节点没发起过 ask 阶段的模型调用（序列 %v）", ls.seq)
	}
	if askIdx+1 >= len(ls.seq) || !strings.HasPrefix(ls.seq[askIdx+1], "tool:") {
		t.Fatalf("ask 之后的下一步不是工具执行（序列 %v）：交接没走画布", ls.seq)
	}

	// ③ 画布上 tools 节点确实执行了两次：产出文件一次、spec 一次（每次 1 个调用）。
	toolsNode := nodeOf(loopdao.LoopNodeTools)
	if toolsNode == nil {
		t.Fatal("出厂 e2e-test 画布上没有 [执行工具] 节点")
	}
	if n := len(runsOf(run.ID, toolsNode.ID)); n != 2 {
		t.Fatalf("[执行工具] 节点应执行 2 次（产出文件 + spec），实际 %d 次（序列 %v）", n, ls.seq)
	}

	// ④ e2e 节点两次进入：第一次 ask（fail + specWritten=false），第二次因 spec 未落盘 skipped。
	e2eNode := nodeOf(loopdao.LoopNodeE2E)
	if e2eNode == nil {
		t.Fatal("出厂 e2e-test 画布上没有 e2e 节点")
	}
	entries := runsOf(run.ID, e2eNode.ID)
	if len(entries) != 2 {
		t.Fatalf("e2e 节点应进入 2 次（ask + 按未覆盖收尾），实际 %d 次（序列 %v）", len(entries), ls.seq)
	}
	var asked, skipped []string
	for _, nr := range entries {
		switch {
		case strings.Contains(nr.JudgeJSON, `"skipped":true`):
			skipped = append(skipped, nr.ResponseJSON+"|"+nr.JudgeJSON)
		case strings.Contains(nr.JudgeJSON, `"pass":false`):
			asked = append(asked, nr.ResponseJSON+"|"+nr.JudgeJSON)
		}
	}
	if len(asked) != 1 {
		t.Fatalf("应恰有一次 e2e 执行是「ask 后 fail」（交工具，尚未测过）：%v", entriesOf(entries))
	}
	if !strings.Contains(asked[0], `"specWritten":false`) {
		t.Fatalf("ask 阶段落库应声明 spec 未落盘（那一刻确实还没有）：%s", asked[0])
	}
	if !strings.Contains(asked[0], "交给画布 [执行工具] 节点") {
		t.Fatalf("ask 阶段的结论应写明「交给画布执行」，用户在轨迹里要能看到这点：%s", asked[0])
	}
	if len(skipped) != 1 || !strings.Contains(strings.ToLower(skipped[0]), "spec") {
		t.Fatalf("第二次进入应按「spec 始终未落盘」skipped 收尾（只催一次）：%v", entriesOf(entries))
	}

	// ⑤ 只催一次：ask 阶段的模型调用全场恰好 1 次；spec 没落地也不会反复烧调用。
	if n := countSeq(ls.seq, "model:e2e-ask"); n != 1 {
		t.Fatalf("向模型要 spec 应恰好 1 次，实际 %d 次（序列 %v）", n, ls.seq)
	}
}

func entriesOf(list []*loopdao.LoopNodeRun) []string {
	var out []string
	for _, nr := range list {
		out = append(out, nr.Status+" judge="+nr.JudgeJSON+" resp="+nr.ResponseJSON)
	}
	return out
}

func countSeq(seq []string, want string) int {
	n := 0
	for _, s := range seq {
		if s == want {
			n++
		}
	}
	return n
}
