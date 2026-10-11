package nodes

// 知识库检索节点的行为判点（夹具与替身在同包 knowledge_test.go）。
//
// 这一格整条链路都不调 LLM，风险全在「递话」与「报错」两头：
//   - 递话：检索块必须进 PendingInject。只写 LastOutput 的话下游 model 节点收不到任何东西
//     （model 从不把 lastOutput 拼进上下文），而画布每一步看起来都正常。
//   - 报错：「环境没就位」绝不能退化成「召回 0 条」。两者在输出上只差一句话，
//     用户却会去拧完全不该动的旋钮（验收判据 A4 的正身）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/kb"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

func TestKnowledgeNodeRecallGoesToInject(t *testing.T) {
	env := newKnEnv(t, map[string]string{
		"退货政策.md": "签收后 7 天内可无理由退货，运费由买家承担。",
		"配送说明.md": "默认发顺丰，偏远地区改发邮政，时效 3 到 5 个工作日。",
	})
	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	out, finish := knExec(t, ctx)

	if finish != "passed" {
		t.Fatalf("finish=%q，期望 passed（输出：%s）", finish, out)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Errorf("NodeRun.Status=%q，期望 done", ctx.NodeRun.Status)
	}
	inject := *ctx.PendingInject
	if inject == "" {
		t.Fatal("检索块没有进 PendingInject——下游 model 节点从不读 lastOutput，" +
			"这一格就会「节点全绿、模型却什么都没收到」")
	}
	if !strings.Contains(inject, "[#1]") {
		t.Errorf("注入块里没有 [#1] 编号（模型将无法标注引用）：%s", inject)
	}
	if !strings.Contains(inject, "退货政策.md") && !strings.Contains(inject, "配送说明.md") {
		t.Errorf("注入块里没有来源文件名，用户无法核对出处：%s", inject)
	}
	// 同一份文本必须既是注入内容、又出现在节点输出里：两处各拼一遍就会漂成
	// 「面板上看得见的那份不是模型收到的那份」。
	if !strings.Contains(out, inject) {
		t.Errorf("节点输出里没有注入块那一份（两屏对不上）：\nout=%s\ninject=%s", out, inject)
	}
	if ctx.LastOutputVal() != out {
		t.Errorf("lastOutput 与返回值不是同一份：lastOutput=%q out=%q", ctx.LastOutputVal(), out)
	}
	trace := knTrace(t, ctx)
	if trace.Int("hits") == 0 {
		t.Errorf("追踪格里 hits=0，实际召回非空：%s", trace.JSON())
	}
	if trace.Int("docCount") != 2 {
		t.Errorf("台账账面 docCount=%d，期望 2（两篇都该灌进去）：%s", trace.Int("docCount"), trace.JSON())
	}
	if trace.Int("chunkCount") == 0 {
		t.Errorf("台账账面 chunkCount=0，向量库里明明写了块：%s", trace.JSON())
	}
	// 查询走「嵌入查询」通道而不是「段落」通道：task-steered 模型两侧前缀不同，
	// 走错通道编译与单条向量都照绿，只有真实检索质量会掉。
	if got := env.embed.queryLog(); len(got) != 1 || got[0] != strings.TrimSpace(ctx.Task) {
		t.Errorf("查询侧收到的文本 = %v，期望恰好是用户原话那一条", got)
	}
}

// TestKnowledgeNodeEmptyRecallIsNotError 召回为空是 A3 的正常结果，不是节点失败。
// 但「空」必须被说出来并递下去：模型读到的提示词仍是「只依据下面资料回答」，
// 没有这句它就会凭空编一份资料。
func TestKnowledgeNodeEmptyRecallIsNotError(t *testing.T) {
	env := newKnEnv(t, map[string]string{"退货政策.md": "签收后 7 天内可无理由退货。"})
	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册", "minScore", "0.95"))
	out, finish := knExec(t, ctx)

	if finish != "passed" {
		t.Fatalf("零召回被判成 %q（期望 passed）：%s", finish, out)
	}
	if ctx.NodeRun.ErrorMsg != "" {
		t.Errorf("零召回不该写 error_msg：%q", ctx.NodeRun.ErrorMsg)
	}
	if *ctx.PendingInject != kbEmptyRecallNotice {
		t.Errorf("零召回没有把那句话递给模型，PendingInject=%q", *ctx.PendingInject)
	}
	if !strings.Contains(out, kbEmptyRecallNotice) {
		t.Errorf("节点输出里没有那句零召回：%s", out)
	}
	if trace := knTrace(t, ctx); trace.Int("hits") != 0 {
		t.Errorf("hits=%d，期望 0：%s", trace.Int("hits"), trace.JSON())
	}
}

// TestKnowledgeNodeUnavailableIsFatal 「环境没就位」绝不能退化成「召回 0 条」。
func TestKnowledgeNodeUnavailableIsFatal(t *testing.T) {
	env := newKnEnv(t, map[string]string{"退货政策.md": "签收后 7 天内可无理由退货。"})
	env.store.setUnavailable("Qdrant 没起（dial tcp 127.0.0.1:6333 被拒绝）")
	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	out, finish := knExec(t, ctx)

	if finish != "error" {
		t.Fatalf("向量库不可用时 finish=%q，期望 error（不许当成零召回）：\n%s", finish, out)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "Qdrant 没起") {
		t.Errorf("error_msg 里没带上不可用的原因，用户无从自救：%q", ctx.NodeRun.ErrorMsg)
	}
	if got := knTrace(t, ctx).Str("fatal"); !strings.Contains(got, "Qdrant 没起") {
		t.Errorf("节点执行明细那一格没写 fatal 原因：%q", got)
	}
	if out != "" {
		t.Errorf("报死时不该还产出文本：%q", out)
	}
	if *ctx.PendingInject != "" {
		t.Errorf("报死时不该往模型那边递话：%q", *ctx.PendingInject)
	}
}

// TestKnowledgeNodeFatalReasons 三条「此刻不可能干活」的缺口，每条都要说清去哪一格自救。
//
// 原来这里第四条是「没填库名」——那一格现在有了缺省（指向的那份目录本身），报死的那一支消失了。
// 缺省能填上的格子才配留空，填不上的（服务没装配、取不到 worker、目录推不出来）才继续报死。
func TestKnowledgeNodeFatalReasons(t *testing.T) {
	env := newKnEnv(t, map[string]string{"退货政策.md": "签收后 7 天内可无理由退货。"})
	cases := []struct {
		name string
		cfg  string
		fix  func(*NodeContext)
		want string
	}{
		{"未装配服务", knCfg("kbRootPath", env.dir, "kbName", "手册"), nil, "知识库服务未装配"},
		{"没填目录且推不出来", knCfg("kbName", "手册"), nil, "未配置数据目录"},
		{"取不到 worker", knCfg("kbRootPath", env.dir, "kbName", "手册"),
			func(c *NodeContext) { c.Host = &daosvc.Worker{} }, "取不到当前 worker"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "未装配服务" {
				t.Cleanup(kb.ReplaceSharedForTest(nil))
			}
			ctx := knCtx(c.cfg)
			if c.fix != nil {
				c.fix(ctx)
			}
			out, finish := knExec(t, ctx)
			if finish != "error" {
				t.Fatalf("finish=%q，期望 error：\n%s", finish, out)
			}
			// 三处出口必须是同一句话：路由看 error_msg、明细看 fatal、引擎看 finish。
			// 少一处就是「报错了但看不见原因」。
			if !strings.Contains(ctx.NodeRun.ErrorMsg, c.want) {
				t.Errorf("error_msg=%q，期望含 %q", ctx.NodeRun.ErrorMsg, c.want)
			}
			if got := knTrace(t, ctx).Str("fatal"); !strings.Contains(got, c.want) {
				t.Errorf("fatal=%q，期望含 %q", got, c.want)
			}
			if ctx.NodeRun.Status != loopdao.LoopStatusError {
				t.Errorf("Status=%q，期望 error", ctx.NodeRun.Status)
			}
		})
	}
}

// TestKnowledgeNodeDefaultsForBothRequiredFields 两格必填都留空时，节点用的是「这个 worker 的
// 工作目录」当数据目录、「那份目录本身」当库名，并且真从那一格里扫出文档、灌进对应那条台账。
//
// 缺省目录是拿 env.svc.DefaultCorpusDir 现推的而不是在测试里复述一遍规则：复述的那份会和
// ResolveWorkerWorkingDir 一起错（本仓老教训——夹具与产品码共享同一个误解时两头都绿）。
func TestKnowledgeNodeDefaultsForBothRequiredFields(t *testing.T) {
	workspace := t.TempDir()
	env := newKnEnvWorkspace(t, nil, workspace)
	dir := env.svc.DefaultCorpusDir("", "worker-w1")
	if dir == "" {
		t.Fatal("接了数据根还是推不出缺省目录（那这条用例量不到缺省链）")
	}
	if dir != filepath.Clean(workspace) && !strings.HasPrefix(filepath.Clean(dir), filepath.Clean(workspace)) {
		t.Fatalf("缺省目录 %q 不在工作区 %q 下面：那会变成第四套目录货币", dir, workspace)
	}
	if err := os.WriteFile(filepath.Join(dir, "退货政策.md"), []byte("签收后 7 天内可无理由退货。"), 0o644); err != nil {
		t.Fatalf("往缺省目录写测试文档失败: %v", err)
	}

	ctx := knCtx(knCfg())
	out, finish := knExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("两格留空时 finish=%q，期望 passed（缺省已能填上，不该再报死）：\n%s", finish, out)
	}
	trace := knTrace(t, ctx)
	if got := filepath.Clean(trace.Str("rootPath")); got != filepath.Clean(dir) {
		t.Errorf("明细里的数据目录 = %q，期望缺省那一份 %q", got, filepath.Clean(dir))
	}
	// 库名＝那份目录：两张各指一个目录的画布因此各有一条台账，不会互相剪掉对方的文档。
	if got := trace.Str("kbName"); got != kb.DefaultBaseName(dir) {
		t.Errorf("明细里的库名 = %q，期望按目录命名的那份 %q", got, kb.DefaultBaseName(dir))
	}
	if trace.Str("kbId") != kb.BaseID("w1", kb.DefaultBaseName(dir)) {
		t.Errorf("kbId 不是按 (worker, 缺省库名) 推出来的：%q", trace.Str("kbId"))
	}
	if trace.Int("docCount") != 1 || trace.Int("hits") == 0 {
		t.Errorf("缺省目录里那一篇没被灌进/召回：docCount=%d hits=%d（%s）",
			trace.Int("docCount"), trace.Int("hits"), trace.JSON())
	}
}

// TestKnowledgeNodeDefaultNameFollowsGivenRoot 只填目录不填库名：库名跟着这一格走，
// 而不是去问缺省工作目录（去问了就是把用户明说的目录换成他没提的另一份）。
func TestKnowledgeNodeDefaultNameFollowsGivenRoot(t *testing.T) {
	workspace := t.TempDir()
	env := newKnEnvWorkspace(t, map[string]string{"退货政策.md": "签收后 7 天内可无理由退货。"}, workspace)
	ctx := knCtx(knCfg("kbRootPath", env.dir))
	out, finish := knExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("finish=%q，期望 passed：\n%s", finish, out)
	}
	trace := knTrace(t, ctx)
	if got := trace.Str("kbName"); got != kb.DefaultBaseName(env.dir) {
		t.Errorf("库名 = %q，期望指向的那份目录 %q（缺省名必须跟着已填的目录，不能去推工作目录）",
			got, kb.DefaultBaseName(env.dir))
	}
	if trace.Str("kbId") != kb.BaseID("w1", kb.DefaultBaseName(env.dir)) {
		t.Errorf("kbId 没跟着缺省库名走：%q", trace.Str("kbId"))
	}
	if trace.Int("docCount") != 1 {
		t.Errorf("台账账面 docCount=%d，期望 1：%s", trace.Int("docCount"), trace.JSON())
	}
}

// TestKnowledgeNodeSameRootSameLedger 同一份目录的三种写法（反斜杠、正斜杠、带尾分隔符）
// 在库名留空时必须落到同一条台账、同一批向量点。
//
// 这一格是这一族最贵的形状：归一没做对时每次换个写法就另起一条账，重灌把前一条的文档当
// 「磁盘上已消失」剪掉，症状是「明明同一个目录，向量库里躺着两份、召回头顶来回换」。
func TestKnowledgeNodeSameRootSameLedger(t *testing.T) {
	env := newKnEnv(t, map[string]string{"退货政策.md": "签收后 7 天内可无理由退货。"})
	first := knCtx(knCfg("kbRootPath", env.dir))
	knExec(t, first)
	dots := len(env.store.points())
	if dots == 0 {
		t.Fatal("第一次执行没写进任何向量块")
	}
	wantID := kb.BaseID("w1", kb.DefaultBaseName(env.dir))
	if got := knTrace(t, first).Str("kbId"); got != wantID {
		t.Fatalf("第一次的 kbId=%q，期望 %q（缺省名的锚点先对不上，后面两条判据都是空的）", got, wantID)
	}

	for _, spelling := range []string{filepath.ToSlash(env.dir), env.dir + string(filepath.Separator)} {
		second := knCtx(knCfg("kbRootPath", spelling))
		out, finish := knExec(t, second)
		if finish != "passed" {
			t.Fatalf("写法 %q 时 finish=%q：\n%s", spelling, finish, out)
		}
		if got := knTrace(t, second).Str("kbId"); got != wantID {
			t.Errorf("写法 %q 另起了一条台账（kbId=%q，期望 %q）：换个分隔符就是两份料", spelling, got, wantID)
		}
		if got := len(env.store.points()); got != dots {
			t.Errorf("写法 %q 之后向量块从 %d 变成 %d（同一份目录被灌成了两份）", spelling, dots, got)
		}
	}
}

// TestKnowledgeNodeKnobsReachSearch topK / minScore 必须真的落到那一次检索上。
// 「面板上填了、代码里没人读」是本仓对假旋钮的既定口径：显示了就必须真生效。
func TestKnowledgeNodeKnobsReachSearch(t *testing.T) {
	env := newKnEnv(t, map[string]string{"a.md": "第一篇内容", "b.md": "第二篇内容", "c.md": "第三篇内容"})
	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册", "topK", "1", "minScore", "0.88"))
	knExec(t, ctx)
	reqs := env.store.searchReqs()
	if len(reqs) != 1 {
		t.Fatalf("检索发了 %d 次，期望 1", len(reqs))
	}
	if reqs[0].topK != 1 {
		t.Errorf("topK 没传下去：%+v", reqs[0])
	}
	if reqs[0].minScore != 0.88 {
		t.Errorf("minScore 没传下去：%+v", reqs[0])
	}
	if reqs[0].kbID != kb.BaseID("w1", "手册") {
		t.Errorf("kb_id=%q，期望按 (worker, 库名) 定位：%q", reqs[0].kbID, kb.BaseID("w1", "手册"))
	}

	// 留空＝继承全局默认，不是「填了 0」。这条一旦反了，出厂画布就是「谁都召回不到东西」，
	// 而配置面板上那两格明明写着全局默认值。
	env2 := newKnEnv(t, map[string]string{"a.md": "第一篇内容"})
	knExec(t, knCtx(knCfg("kbRootPath", env2.dir, "kbName", "手册")))
	reqs2 := env2.store.searchReqs()
	if len(reqs2) != 1 {
		t.Fatalf("检索发了 %d 次，期望 1", len(reqs2))
	}
	d := kb.DefaultConfig()
	if reqs2[0].topK != d.DefaultTopK || reqs2[0].minScore != d.DefaultMinScore {
		t.Errorf("留空时没继承全局默认：got=%d/%v want=%d/%v",
			reqs2[0].topK, reqs2[0].minScore, d.DefaultTopK, d.DefaultMinScore)
	}
}

// TestKnowledgeNodeLazyIngest 首次执行整库入库，之后不再重灌；上次失败过的必须重来。
func TestKnowledgeNodeLazyIngest(t *testing.T) {
	env := newKnEnv(t, map[string]string{"a.md": "第一篇内容", "b.md": "第二篇内容"})
	first := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	out, _ := knExec(t, first)
	if !strings.Contains(out, "本轮索引") {
		t.Errorf("首跑没写明「本轮索引」，慢就看不见：\n%s", out)
	}
	pts := len(env.store.points())
	if pts == 0 {
		t.Fatal("首跑没有往向量库写任何块")
	}
	if !knTrace(t, first).Has("ingest") {
		t.Errorf("首跑的明细里没有 ingest 那一段：%s", knTrace(t, first).JSON())
	}

	second := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	out2, _ := knExec(t, second)
	if strings.Contains(out2, "本轮索引") {
		t.Errorf("第二次仍在报「本轮索引」（增量没生效，每次都在重灌整库）：\n%s", out2)
	}
	if got := len(env.store.points()); got != pts {
		t.Errorf("第二次执行后向量库块数从 %d 变成 %d", pts, got)
	}
	if knTrace(t, second).Has("ingest") {
		t.Errorf("第二次不该再动手入库：%s", knTrace(t, second).JSON())
	}

	// 上次整库失败（status=error）必须重来：拿一份残缺集合去检索、再把它当成「资料不足」，
	// 是这一族最贵的静默。
	env.setBaseStatus(t, "手册", kb.BaseStatusError)
	third := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	knExec(t, third)
	if !knTrace(t, third).Has("ingest") {
		t.Errorf("status=error 时没有重灌：%s", knTrace(t, third).JSON())
	}
}

// TestKnowledgeNodeQueryFrom task=用户原话（出厂默认）/ last=上游产出 / 非法值回落 task。
func TestKnowledgeNodeQueryFrom(t *testing.T) {
	cases := []struct {
		queryFrom string
		want      string
	}{
		{"", "用户原话：退货政策怎么说"},
		{"task", "用户原话：退货政策怎么说"},
		{"last", "上游产出：退货政策怎么说"},
		{"both", "用户原话：退货政策怎么说"},
	}
	for _, c := range cases {
		env := newKnEnv(t, map[string]string{"a.md": "第一篇内容"})
		cfg := []string{"kbRootPath", env.dir, "kbName", "手册"}
		if c.queryFrom != "" {
			cfg = append(cfg, "queryFrom", c.queryFrom)
		}
		knExec(t, knCtx(knCfg(cfg...)))
		got := env.embed.queryLog()
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("queryFrom=%q 时查询文本=%v，期望恰好是 %q", c.queryFrom, got, c.want)
		}
	}
}

// TestKnowledgeNodeNeverCallsLLM 本节点一次 LLM 都不调：不进「七类调 LLM」名单、不进压缩入口名单，
// 也不该烧掉一次模型调用（engine_run 的入口判定与轮次自增只认 model|tools）。
func TestKnowledgeNodeNeverCallsLLM(t *testing.T) {
	env := newKnEnv(t, map[string]string{"a.md": "第一篇内容"})
	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	ls := &knPoisonSession{t: t}
	ctx.LS = ls
	knExec(t, ctx)
	if *ctx.Calls != 0 {
		t.Errorf("知识库节点把调用计数从 0 加到了 %d——它不该调模型", *ctx.Calls)
	}
	if ls.calls != 0 {
		t.Errorf("知识库节点调了 %d 次会话（ModelStep/ToolStep），它一次都不该调", ls.calls)
	}
}

// knPoisonSession 一旦被使用就当场判红的会话桩：知识库节点压根不该碰它。
type knPoisonSession struct {
	t     *testing.T
	calls int
}

func (s *knPoisonSession) ModelStep(string) (*model.ChatResponse, error) {
	s.calls++
	s.t.Fatal("知识库节点调用了 ModelStep——这一类节点的定义就是不调 LLM")
	return nil, nil
}

func (s *knPoisonSession) ToolStep([]model.ToolCall) (bool, string, error) {
	s.calls++
	s.t.Fatal("知识库节点调用了 ToolStep")
	return false, "", nil
}

func (s *knPoisonSession) SessionID() string { return "poison" }
func (s *knPoisonSession) Close()            {}

// TestKnowledgeBlockNumberingAndClipping 拼装层的三条口径：编号按召回名次、正文为空的块跳过、
// maxContextChars 只截正文而不截编号与来源行。
func TestKnowledgeBlockNumberingAndClipping(t *testing.T) {
	hits := []kb.Hit{
		{Score: 0.91, Payload: kb.Payload{SourceName: "a.md", ChunkIdx: 0, Text: "第一块正文"}},
		{Score: 0.88, Payload: kb.Payload{SourceName: "b.md", ChunkIdx: 0, Text: "   "}},
		{Score: 0.85, Payload: kb.Payload{SourceName: "c.md", ChunkIdx: 0, Text: "第三块正文比较长，装不下时要截。"}},
	}
	block, included, omitted := knowledgeBlock(hits, 4000)
	if included != 2 || omitted != 0 {
		t.Fatalf("included=%d omitted=%d，期望 2/0（正文为空的那块该跳过）", included, omitted)
	}
	// 编号跟着召回名次走（[#2] 缺席是「那块没有正文」，不是「只召回到两条」）：
	// 模型标的引用号必须能在台账里查到同一名次，重排会让引用指向错的资料。
	if !strings.Contains(block, "[#1]") || !strings.Contains(block, "[#3]") || strings.Contains(block, "[#2]") {
		t.Errorf("编号没按召回名次排：%s", block)
	}
	if !strings.Contains(block, "相似度 0.91") {
		t.Errorf("块里没有相似度读数：%s", block)
	}

	block2, included2, omitted2 := knowledgeBlock(hits, 24)
	if included2 != 1 {
		t.Errorf("第一条就装不下时 included=%d，期望 1（已检索到东西却注入空文本，与零召回长得一模一样）", included2)
	}
	if omitted2 != 1 {
		t.Errorf("omitted=%d，期望 1（第三块装不下）", omitted2)
	}
	if !strings.Contains(block2, "[#1]") || !strings.Contains(block2, kbClipMark) {
		t.Errorf("截断时编号或截断标记丢了：%s", block2)
	}
	if strings.Contains(block2, "第三块") {
		t.Errorf("装不下的那块仍然被塞进去了：%s", block2)
	}
}

// TestKnowledgeCfgOf 配置层的兜底口径：留空／0／负数都算「没填」，非法 queryFrom 回落 task。
func TestKnowledgeCfgOf(t *testing.T) {
	node := func(cfg string) *loopdao.LoopNode {
		return &loopdao.LoopNode{Type: loopdao.LoopNodeKnowledge, WorkConfigJSON: cfg}
	}
	if got := knowledgeCfgOf(nil); got.QueryFrom != kbQueryFromTask || got.MaxContextChars != kbDefaultContextChars {
		t.Errorf("nil 节点没兜到默认：%+v", got)
	}
	for _, raw := range []string{"", "{}", `{"topK":0,"minScore":-1,"maxContextChars":0}`,
		`{"topK":null,"minScore":null,"maxContextChars":null}`, `{"topK":"","maxContextChars":""}`} {
		c := knowledgeCfgOf(node(raw))
		if c.TopK != 0 || c.MinScore != 0 || c.MaxContextChars != kbDefaultContextChars {
			t.Errorf("配置 %s 的兜底不对：%+v（旋钮留空必须是 0=继承全局，MaxContext 必须是默认值）", raw, c)
		}
	}
	c := knowledgeCfgOf(node(`{"kbRootPath":" D:/docs ","kbName":" 手册 ","kbServerUrl":" http://10.9.9.9:6333 ","topK":3,"minScore":0.7,"queryFrom":"last","maxContextChars":99}`))
	if c.RootPath != "D:/docs" || c.Name != "手册" {
		t.Errorf("首尾空白没去掉：%+v", c)
	}
	if c.ServerURL != "http://10.9.9.9:6333" {
		t.Errorf("节点填的向量库地址没生效或首尾空白没去掉：%q", c.ServerURL)
	}
	if c.TopK != 3 || c.MinScore != 0.7 || c.QueryFrom != kbQueryFromLast || c.MaxContextChars != 99 {
		t.Errorf("显式配置没生效：%+v", c)
	}
	// 地址留空必须是空串而不是「某种默认值」：空串才走全机默认，非空才派生句柄。
	for _, raw := range []string{"{}", `{"kbServerUrl":""}`, `{"kbServerUrl":"   "}`} {
		if got := knowledgeCfgOf(node(raw)).ServerURL; got != "" {
			t.Errorf("配置 %s 的地址应留空（= 继承全机默认），实得 %q", raw, got)
		}
	}
	if got := knowledgeCfgOf(node(`{"queryFrom":"both"`)).QueryFrom; got != kbQueryFromTask {
		t.Errorf("非法 queryFrom 应回落 task，实得 %q", got)
	}
}

// TestKnowledgeHeadlineCarriesEveryReading 抬头那两行的每个数字都必须真来自账面：
// 「N 篇 / M 块」「命中 / 注入 / 未注入」是面板上唯一能核对入库是否对得上的地方。
func TestKnowledgeHeadlineCarriesEveryReading(t *testing.T) {
	env := newKnEnv(t, map[string]string{"a.md": "第一篇内容", "b.md": "第二篇内容", "c.md": "第三篇内容"})
	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册", "topK", "2", "maxContextChars", "24"))
	out, _ := knExec(t, ctx)
	for _, want := range []string{"3 篇", "命中 2 条", "注入 1 条", "另有 1 条因 maxContextChars 未注入"} {
		if !strings.Contains(out, want) {
			t.Errorf("抬头里缺 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "命中 0 条") {
		t.Errorf("明明配了 topK=2 却报零召回：\n%s", out)
	}
}

// knBaseServerURL 直接读台账那一列：它是「向量此刻在哪台」的唯一账面出处，
// 判「节点上那格地址真的落到了库里」只能问库，不能问节点输出。
func knBaseServerURL(t *testing.T, env *knEnv, name string) string {
	t.Helper()
	var got string
	err := env.db.DB().QueryRow(`SELECT server_url FROM knowledge_bases WHERE worker_id='w1' AND name=?`, name).Scan(&got)
	if err != nil {
		t.Fatalf("读 %s 的 server_url 失败: %v", name, err)
	}
	return got
}

// knSetBaseServerURL 把那一列摆成指定形状（造「补列之前建的库」那一格用的就是它）。
func knSetBaseServerURL(t *testing.T, env *knEnv, name, url string) {
	t.Helper()
	res, err := env.db.DB().Exec(`UPDATE knowledge_bases SET server_url=? WHERE worker_id='w1' AND name=?`, url, name)
	if err != nil {
		t.Fatalf("改 %s 的 server_url 失败: %v", name, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("改 server_url 影响 %d 行，期望 1（库名或 worker 对不上，用例的锚点漂了）", n)
	}
}

// TestKnowledgeNodeServerUrlKnob 那一格是「只改寻址」的旋钮，而它必须三处同时看得见：
// 节点输出（打了哪台）、追踪明细（填没填、换机读数）、台账（向量此刻在哪台）。
//
// 三处少任何一处，下一轮就没人知道该不该重嵌——「静默零召回」正是从这里长出来的。
func TestKnowledgeNodeServerUrlKnob(t *testing.T) {
	env := newKnEnv(t, map[string]string{"a.md": "第一篇内容", "b.md": "第二篇内容"})
	home := env.svc.BaseURL()

	first := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	out1, _ := knExec(t, first)
	if !strings.Contains(out1, "向量库 "+home) || !strings.Contains(out1, "全机默认") {
		t.Errorf("留空那一轮没把「打的哪台、这格是空的」说出来：\n%s", out1)
	}
	if got := knBaseServerURL(t, env, "手册"); got != home {
		t.Errorf("台账 server_url = %q，期望落的是换好的生效值 %q", got, home)
	}

	other := "http://10.9.9.9:6333"
	second := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册", "kbServerUrl", "  "+other+"  "))
	out2, finish2 := knExec(t, second)
	if finish2 != "passed" {
		t.Fatalf("换机那轮判成 %q：\n%s", finish2, out2)
	}
	tr2 := knTrace(t, second)
	if tr2.Str("serverUrl") != other {
		t.Errorf("明细里 serverUrl = %q，期望清理后的 %q（前后空格传下去就是一部打不到的服务器）", tr2.Str("serverUrl"), other)
	}
	ing := tr2.Obj("ingest")
	if ing == nil {
		t.Fatalf("换机那轮明细里没有 ingest 段（节点以为不用重灌）：%s", tr2.JSON())
	}
	if ing.Int("updated") != 2 || ing.Int("unchanged") != 0 {
		t.Errorf("换机那轮 = 重灌 %d/未变 %d，期望 2/0：内容哈希的短路没绕开，向量还留在旧那台",
			ing.Int("updated"), ing.Int("unchanged"))
	}
	if ing.Str("fromServerUrl") != home {
		t.Errorf("明细里的换机读数 = %q，期望旧那台 %q", ing.Str("fromServerUrl"), home)
	}
	if !strings.Contains(out2, "（节点填写）") || !strings.Contains(out2, "地址从「"+home+"」换过来") {
		t.Errorf("抬头没把「这格是填的、从哪台换过来」说给用户：\n%s", out2)
	}
	if got := knBaseServerURL(t, env, "手册"); got != other {
		t.Errorf("整库落到新那台之后台账 = %q，期望 %q", got, other)
	}

	// 第三轮：地址没再动，增量照旧——换机只能发生一次，不能每轮重灌整库。
	third := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册", "kbServerUrl", other))
	out3, _ := knExec(t, third)
	if strings.Contains(out3, "本轮索引") {
		t.Errorf("同一台地址的第三轮仍在重灌：\n%s", out3)
	}
	if knTrace(t, third).Has("ingest") {
		t.Errorf("同一台地址的第三轮不该再动手入库：%s", knTrace(t, third).JSON())
	}
}

// TestKnowledgeNodeLegacyBlankAddress 补列之前建的库：那一列是空串。
//
// 这一格的两种错法都不响：把它当「向量在别处」＝每一次执行都重嵌整库；
// 直接跳过入库＝这一列永远空着，之后改地址再也没人判得出来。
// 真形状是「扫一遍、一篇都不重嵌、然后把列填上真读数」。
func TestKnowledgeNodeLegacyBlankAddress(t *testing.T) {
	env := newKnEnv(t, map[string]string{"a.md": "第一篇内容", "b.md": "第二篇内容"})
	home := env.svc.BaseURL()
	knExec(t, knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册")))
	knSetBaseServerURL(t, env, "手册", "")

	ctx := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册"))
	out, finish := knExec(t, ctx)
	if finish != "passed" {
		t.Fatalf("legacy 空地址那轮判成 %q：\n%s", finish, out)
	}
	tr := knTrace(t, ctx)
	ing := tr.Obj("ingest")
	if ing == nil {
		t.Fatalf("空地址那一轮没有入库那一段（列是空的，节点无从判断向量在哪台，必须扫一遍）：%s", tr.JSON())
	}
	if ing.Int("updated") != 0 || ing.Int("unchanged") != 2 || ing.Int("chunks") != 0 {
		t.Errorf("空地址那一轮 = 重灌 %d/未变 %d/写块 %d，期望 0/2/0：为了填一列空值重嵌了整库",
			ing.Int("updated"), ing.Int("unchanged"), ing.Int("chunks"))
	}
	if ing.Has("fromServerUrl") {
		t.Errorf("空地址那一轮被记成了换机（读数 %q）：台账那一列是「还没记过」，不是「记的是另一台」",
			ing.Str("fromServerUrl"))
	}
	if got := knBaseServerURL(t, env, "手册"); got != home {
		t.Errorf("跑完一轮之后台账 = %q，期望盖章成 %q", got, home)
	}

	// 盖完章之后改地址，这一轮就该判成换机了（前一条证「不重嵌」，这一条证「判得出来」）。
	ctx2 := knCtx(knCfg("kbRootPath", env.dir, "kbName", "手册", "kbServerUrl", "http://10.9.9.9:6333"))
	knExec(t, ctx2)
	if ing2 := knTrace(t, ctx2).Obj("ingest"); ing2 == nil || ing2.Str("fromServerUrl") != home {
		t.Errorf("盖章之后再换机，明细里的读数 = %v，期望 %q（空值那一格没被补齐的话，这一路永远不响）",
			ing2, home)
	}
}
