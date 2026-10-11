package web

// 同步 /chat 的用户消息落库围栏（记忆系统优化 阶段4 / D-1 的副产物）。
//
// 起因是 e2e 套件 user_memory 里那条「注入不落库」的判据：它要求会话历史**必须有本轮用户原文**、
// 同时**不得有记忆块**，两半配对才判得出「投影 vs 落库」。跑出来前半就挂了——
// GET /api/ai/workers/:id/messages 只有 assistant 那一行（225 字节，`#R1#` 找不到）。
// 根因不在记忆，在路径：全仓写「用户消息行」的只有排队路径 runOne 与插话 interject，
// 同步 /chat（前端把流式偏好关掉时走的那条，06-send-streaming.js 的 submitSync）直接调 RunChat，
// 而 agent 与画布节点刻意只写内存上下文、不写消息表（NewLoopSession 注释明写）。
// 用户视角的后果：这一轮答得正常，刷新后自己那句话凭空消失，下一轮上下文里也没有它。
//
// 所以这里不钉「chat_handler.go 里有没有 AppendUserMessage」这一句（那是黑名单式 Contains，
// 挪个函数就躲过），钉的是**整类不变量**：凡是调 RunChat 的地方，同一个函数体内、且在那一次调用
// **之前**，必须先把用户消息落库。将来再加第三条同步入口（比如批量重放）也会被同一格抓住。
//
// 三份文档/代码同源也一并钉住：置了 UserPersisted 就必须真的不再注入（否则模型收到两遍这句话），
// 而「不再注入」之所以成立，靠的是建会话时从消息表 LoadContext 把那句话读回来。

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// runChatSite 一处 RunChat 调用：file 是相对本包的路径，fn 是所属函数名，
// runAt/appendAt 是该调用与「用户消息落库动作」在函数体内的字节偏移（未找到为 -1）。
type runChatSite struct {
	file, fn string
	runAt    int
	appendAt int
}

// runChatSites 扫出全仓非测试源码里的 RunChat **调用点**（定义处 `) RunChat(` 不吃进），
// 返回每一处的 file/fn 与两个偏移，供逐点判「先落库、再调模型」。
//
// 按调用点逐个判，而不是按文件判：同一份文件里另一处的落库不能替这一处过关——
// chat_handler.go 里恰好还有一个 interject 也调 AppendUserMessage，全文 Contains 会在
// runSyncChat 删掉落库之后照样绿。
func runChatSites(t *testing.T) []runChatSite {
	t.Helper()
	var sites []runChatSite
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		src := goStripLineComments(lf(string(b)))
		if !strings.Contains(src, ".RunChat(") {
			return nil
		}
		// 顶层函数切段：Go 的函数签名一律顶格，切在 `\nfunc ` 上足够准。
		cuts := []int{0}
		for _, idx := range regexp.MustCompile(`(?m)^func `).FindAllStringIndex(src, -1) {
			cuts = append(cuts, idx[0])
		}
		for _, rc := range regexp.MustCompile(`\.RunChat\(`).FindAllStringIndex(src, -1) {
			at := rc[0]
			start := 0
			name := "?"
			for _, c := range cuts {
				if c <= at {
					start = c
				}
			}
			if m := regexp.MustCompile(`^func (\([^)]*\) )?([A-Za-z0-9_]+)`).FindStringSubmatch(src[start:]); m != nil {
				name = m[2]
			}
			body := src[start:]
			appendAt := strings.Index(body, "AppendUserMessage(")
			if pa := strings.Index(body, "persistSyncUserMessage("); pa >= 0 && (appendAt < 0 || pa < appendAt) {
				appendAt = pa
			}
			sites = append(sites, runChatSite{p, name, at - start, appendAt})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 ../ 失败：%v", err)
	}
	return sites
}

// TestEveryRunChatCallSitePersistsTheUserMessageFirst 整类不变量：先落库，再调模型。
func TestEveryRunChatCallSitePersistsTheUserMessageFirst(t *testing.T) {
	sites := runChatSites(t)
	// 下限闸：读不到调用点＝围栏失去抓手，比红更糟的是假绿。
	if len(sites) < 2 {
		t.Fatalf("只认出 %d 个 RunChat 调用点（下限 2）：写法漂移或调用被改名，本围栏已空转：%v", len(sites), sites)
	}
	for _, s := range sites {
		if s.appendAt < 0 {
			t.Fatalf("%s 的 %s 调了 RunChat 却没有用户消息落库动作：这条路径的回答不进历史，"+
				"刷新后用户自己那句话消失（agent 侧只写内存上下文，不会替你落库）", s.file, s.fn)
		}
		if s.appendAt > s.runAt {
			t.Fatalf("%s 的 %s：落库排在了 RunChat 之后（偏移 %d > %d）。模型挂掉的那一轮就没有这句话了，"+
				"而 runOne 的口径是「先落库再调模型」", s.file, s.fn, s.appendAt, s.runAt)
		}
	}
}

// TestPersistSyncUserMessageShape 同步路径那半只手抄的形状：空文本不入库、附件一起入库、
// 只有真落库了才置 UserPersisted。
func TestPersistSyncUserMessageShape(t *testing.T) {
	chat := readGo(t, "handler/chat_handler.go")
	fn := goFuncBody(t, chat, "func (h *ChatHandler) persistSyncUserMessage(req *agentsvc.AgentRequest) {")

	// ① 空提交守卫：少了它，一条 content 为空的用户气泡会落进历史，下一轮模型看到一个空的 user 轮。
	if !strings.Contains(fn, `if req == nil || strings.TrimSpace(req.UserText) == "" {`) {
		t.Fatalf("缺空文本守卫（整行逐字）：\n%s", fn)
	}
	// ② 四个操作数缺一不可：图片与附件不进那一行，历史里的这条就没有附件，
	//    而排队路径的 user_msg 帧注释里明写「content / images / attachments 缺一不可」。
	if !strings.Contains(fn, `if h.owner.AppendUserMessage(req.SessionID(), req.UserText, req.Images, req.Attachments) != "" {`) {
		t.Fatalf("落库调用不再是「四个操作数 + 返回值判非空」这一形状：\n%s", fn)
	}
	// ③ 置位必须挂在那条 if 里面：无条件置 true 时，落库失败（会话行缺失，返回空串）也会让
	//    model 节点不再注入 —— 模型这一轮压根没收到用户的话，比历史缺一条更难查。
	if n := strings.Count(fn, "req.UserPersisted = true"); n != 1 {
		t.Fatalf("req.UserPersisted = true 出现 %d 次（应为 1，且只在落库成功那一支）：\n%s", n, fn)
	}
	if !regexp.MustCompile(`\) != "" \{\s*\n\s*req\.UserPersisted = true`).MatchString(fn) {
		t.Fatalf("UserPersisted 的置位没有紧跟在落库返回值判非空的分支里（顺序/缩进被改）：\n%s", fn)
	}
	// ④ 这一手必须在 producing 窗口开之前、RunChat 之前被调用（同文件内的相对顺序）。
	run := goFuncBody(t, chat, "func (h *ChatHandler) runSyncChat(")
	cAt := strings.Index(run, "h.persistSyncUserMessage(req)")
	rAt := strings.Index(run, "h.owner.RunChat(")
	if cAt < 0 || rAt < 0 || cAt > rAt {
		t.Fatalf("runSyncChat 里没有「先落库再跑 agent」这一顺序（调用=%d RunChat=%d）：\n%s", cAt, rAt, run)
	}
	// ⑤ 同一句挂成 `defer` 时，上面那条文本顺序判据吃不住（defer 语句仍写在 RunChat 之前），
	//    但语义反了：它到函数返回才执行，也就是模型调用之后。而「先落库」要买的就是
	//    「模型那一轮挂了也不丢用户输入」，以及助手回复的 seq 排在这句话之后。
	if strings.Contains(run, "defer h.persistSyncUserMessage(") {
		t.Fatal("落库被挂成 defer：它在 RunChat 之后才执行，等于没落库")
	}
}

// TestPersistedFlagIsHonouredDownstream 契约的下半段：置了位，下游就必须真的不再注入，
// 且那句话仍要经消息表回到上下文。
//
// 这一条防的是「把 chat_handler 那一句删了」以外的另一种改法：有人觉得「统一由节点注入更整齐」，
// 于是去掉 model 节点里的 !ctx.UserPersisted 判据 —— 同步路径会立刻变成两条一样的 user 消息
//（表里一条 + 节点注入一条），token 白烧、模型还可能复读。测试里那条断言（runOne 不重复注入）
// 吃的是排队路径，覆盖不到这一支。
func TestPersistedFlagIsHonouredDownstream(t *testing.T) {
	nodes := readGo(t, "../loop/nodes/model.go")
	if !strings.Contains(nodes, "if !ctx.UserPersisted {") {
		t.Fatal("model 节点不再按 UserPersisted 决定要不要把任务文本注入上下文：同步路径会出现两条重复的用户消息")
	}
	loop := readGo(t, "../agent/impl/loop_session.go")
	if !strings.Contains(loop, "history := a.memory.LoadContext(sessionID)") {
		t.Fatal("NewLoopSession 不再从消息表读历史：调度器「已落库、无需再注入」的前提不成立，"+
			"落库的那句话根本进不了模型上下文")
	}
}
