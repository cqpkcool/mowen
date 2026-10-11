package kb_test

// 判据 A3：这条链路召得回真东西吗（docs/knowledge-base-embeddinggemma-qdrant.md §8.4）。
//
// 前面那些判据量的都是「没坏」——形状对、错误不静默、构建门禁守得住。这一条量的是「有没有用」，
// 而用户当初否掉知识库的理由正是「效果应该不怎么好」。所以它必须是真的跑一次：
// 真模型（.mowen/models/embeddinggemma-2）、真 Qdrant、真语料（本仓库 docs/）、真台账（SQLite）。
// 任何一环换成替身，这个数字就只是我自己写给看的。
//
// 开闸才跑：`MOWEN_KB_A3=1 go test ./internal/kb -run '^TestA3Recall$' -v`。
// 闸开着却缺模型/缺 Qdrant ⇒ 记 Fatalf 而不是 Skip。理由见 paths.go 里那条旧坑：
// 「两条金标准测试一起 skip（假绿）」——一条需要外部资源的判据，静默跳过等于从未存在。
//
// 期望文档是**手写**的（每张查询卡标一份该命中的 md），命中与否由脚本现算，不做人工判断。
// 阈值不达就如实登记为不达，不收口。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	"github.com/mowen/mowen-go/src/internal/kb"
	_ "github.com/mowen/mowen-go/src/internal/kb/gemma"
	_ "github.com/mowen/mowen-go/src/internal/kb/qdrant"
)

const (
	a3EnvGate = "MOWEN_KB_A3"

	// 阈值出自 §1 的 A3 行：recall@5 ≥ 0.80、recall@1 ≥ 0.50。
	a3NeedRecallAt5 = 0.80
	a3NeedRecallAt1 = 0.50
	a3TopK          = 5
)

// a3Query 一张手写查询卡：q 是用户会打进节点的那句话，want 是它应当命中的那份文档的文件名。
type a3Query struct {
	q    string
	want string
}

// a3Queries 20 条，尽量铺在语料的各个面上：五篇设计文档、两本账（功能地图与优化方案）、
// 一篇外部知识（8 种 agent 架构）、git 管理与知识库自身。
//
// 每张卡的 want 只有一枚，所以「两份文档都在讲同一件事」会被如实记成漏召——那正是效果的一部分。
var a3Queries = []a3Query{
	{"压缩失败时默认往哪一边失效，为什么要翻转这个方向", "agentloop-context-compression-redesign.md"},
	{"提交的上下文一共存在哪些地方，取数又经过哪些表", "agentloop-context-storage-and-dataflow.md"},
	{"多轮对话为什么会失忆，三条失忆链分别是什么", "anti-amnesia-recall-design.md"},
	{"长期记忆的锚点块是每次请求都注入的那一层吗", "anti-amnesia-recall-design.md"},
	{"任务级回退怎么规划把工作区还原回去", "git-management.md"},
	{"分支名的合法性校验规则写在哪一段", "git-management.md"},
	{"影子快照是怎么统计出一轮里的改动数量的", "git-management.md"},
	{"EmbeddingGemma 的外部权重文件叫什么，为什么改名要两处一起改", "knowledge-base-embeddinggemma-qdrant.md"},
	{"向量库为什么只走 REST 而不引入 gRPC SDK", "knowledge-base-embeddinggemma-qdrant.md"},
	{"知识库节点的七格旋钮分别对应哪些配置键", "knowledge-base-embeddinggemma-qdrant.md"},
	{"记忆系统写侧的红线执法的是哪一半", "memory-system-analysis.md"},
	{"每个会话的记忆体量上限住在哪个环节", "memory-system-analysis.md"},
	{"画布引擎一共注册了哪几种节点类型", "project-function-map.md"},
	{"HTTP 接口面一共有多少条路由", "project-function-map.md"},
	{"前端表面和分片文件是怎么对应的", "project-function-map.md"},
	{"删掉 compression_snapshots 和 todos 两张死表属于哪个回合", "project-optimization-plan.md"},
	{"启动被 MCP 握手挡在监听之前是怎么解开的", "project-optimization-plan.md"},
	{"状态流每个事件对每个连接都全量查一遍库，怎么改成共享一份读数", "project-optimization-plan.md"},
	{"ReAct 和 Plan-and-Execute 这两种 agent 架构差在哪", "8种ai agent架构.md"},
	{"Supervisor 主管工作者层级式真正的价值是什么", "8种ai agent架构.md"},
}

// TestA3Recall 把 docs/ 灌进真向量库，再按 20 张手写卡量 recall@1/@3/@5。
func TestA3Recall(t *testing.T) {
	if os.Getenv(a3EnvGate) != "1" {
		t.Skipf("A3 要真模型 + 真 Qdrant，只在显式开闸时跑：%s=1 go test ./internal/kb -run '^TestA3Recall$' -v", a3EnvGate)
	}
	if len(a3Queries) != 20 {
		t.Fatalf("查询卡数目不符：期望 20 张，实得 %d（§8.4 钉的是 20 条手写查询）", len(a3Queries))
	}

	docsDir, err := filepath.Abs(filepath.Join("..", "..", "..", "docs"))
	if err != nil {
		t.Fatalf("解析语料目录失败: %v", err)
	}
	if info, e := os.Stat(docsDir); e != nil || !info.IsDir() {
		t.Fatalf("语料目录不在: %s（这一条判据靠本仓库自己的 docs/，换目录就没得量了）", docsDir)
	}

	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatalf("建测试库失败: %v", err)
	}
	defer func() { _ = ds.Close() }()
	// knowledge_bases.worker_id 挂着外键，缺这行整库入库会死在约束上（与节点夹具同一份形状）。
	if _, e := ds.DB().Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','worker-w1',1000,1000)`); e != nil {
		t.Fatalf("建 worker 行失败: %v", e)
	}

	cfg := kb.DefaultConfig()
	// 集合名带上切块参数：改了一颗切块旋钮就换一份集合，否则旧块会留在库里参与召回，
	// 量出来的数混着两套切法的向量，而账面看不出来。
	cfg.Collection = fmt.Sprintf("mowen_kb_a3_c%d_o%d", cfg.ChunkChars, cfg.ChunkOverlapChars)
	cfg.DefaultTopK = a3TopK
	// 阈值压到近乎不设：A3 判的是「向量召得回吗」，不是「出厂阈值卡得对不对」。
	// 0.7 那道闸留在这里当干扰项，会让漏召分不清是模型不行还是分数被滤掉了。
	cfg.DefaultMinScore = 0.01
	cfg.IngestTimeout = 3600

	svc := kb.NewService(cfg, kb.NewSqliteMeta(ds.DB(), nil))
	defer func() { _ = svc.Close() }()

	if ok, why := svc.Ready(); !ok {
		t.Fatalf("开闸了却跑不了真链路：%s", why)
	}

	ctx := context.Background()
	start := time.Now()
	base, res, err := svc.Ingest(ctx, "w1", "a3-docs", docsDir)
	if err != nil {
		t.Fatalf("整目录入库失败: %v", err)
	}
	ingestElapsed := time.Since(start)
	t.Logf("入库：%d 篇扫到 / %d 块写入 / 失败 %d / 跳过 %d，用时 %s，集合 %s",
		res.Scanned, res.Chunks, res.Failed, res.Skipped, ingestElapsed.Round(time.Millisecond), cfg.Collection)
	for _, e := range res.Errors {
		t.Logf("  入库错误：%s", e)
	}
	if res.Chunks < 100 {
		t.Fatalf("块数少得可疑：%d 块（docs/ 有十份 md，这个数说明扫描或切块没真跑到）", res.Chunks)
	}
	if res.Failed > 0 {
		t.Fatalf("有文档解析/嵌入失败（%d 篇），这份账面不能用来算召回", res.Failed)
	}
	chunksPerSec := float64(res.Chunks) / ingestElapsed.Seconds()
	t.Logf("吞吐：%.1f 块/秒", chunksPerSec)

	type row struct {
		q, want string
		rank    int
		got     []string
		score0  float64
	}
	rows := make([]row, 0, len(a3Queries))
	var hit1, hit3, hit5 int
	searchStart := time.Now()
	for _, c := range a3Queries {
		hits, err := svc.Search(ctx, base.ID, c.q, a3TopK, 0)
		if err != nil {
			t.Fatalf("查询 %q 失败: %v", c.q, err)
		}
		r := row{q: c.q, want: c.want, rank: 0, got: make([]string, 0, len(hits))}
		for i, h := range hits {
			r.got = append(r.got, fmt.Sprintf("%s(%.3f)", h.Payload.SourceName, h.Score))
			if r.rank == 0 && h.Payload.SourceName == c.want {
				r.rank = i + 1
			}
		}
		if len(hits) > 0 {
			r.score0 = hits[0].Score
		}
		if r.rank == 1 {
			hit1++
		}
		if r.rank > 0 && r.rank <= 3 {
			hit3++
		}
		if r.rank > 0 && r.rank <= 5 {
			hit5++
		}
		rows = append(rows, r)
	}
	n := len(a3Queries)
	at1, at3, at5 := float64(hit1)/float64(n), float64(hit3)/float64(n), float64(hit5)/float64(n)

	sort.Slice(rows, func(i, j int) bool { return rows[i].rank < rows[j].rank })
	for _, r := range rows {
		verdict := "MISS"
		if r.rank > 0 {
			verdict = fmt.Sprintf("hit@%d", r.rank)
		}
		t.Logf("%-6s want=%s\n         q=%s\n         top%d=%v",
			verdict, r.want, r.q, len(r.got), r.got)
	}
	t.Logf("查询耗时 %s，平均 %.0f 毫秒/条",
		time.Since(searchStart).Round(time.Millisecond), time.Since(searchStart).Seconds()*1000/float64(n))
	t.Logf("实测 recall@1=%.2f recall@3=%.2f recall@5=%.2f（语料 %d 块 / %d 份文档，线 @1>=%.2f @5>=%.2f）",
		at1, at3, at5, res.Chunks, countDocs(docsDir), a3NeedRecallAt1, a3NeedRecallAt5)

	if at5 < a3NeedRecallAt5 || at1 < a3NeedRecallAt1 {
		t.Errorf("A3 未达标：recall@1=%.2f（线 %.2f）、recall@5=%.2f（线 %.2f）。"+
			"按 §8.4 的口径这不叫失败叫「还没收口」：把 chunkChars / minScore / 前缀 / 是否 MRL 截维当旋钮实测，"+
			"不达线不收口、也不假装收口。", at1, a3NeedRecallAt1, at5, a3NeedRecallAt5)
	}
}

// countDocs 数语料里有几份参与召回的文档（只数白名单里那两类扩展名）。
func countDocs(dir string) int {
	var n int
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if ext := strings.ToLower(filepath.Ext(p)); ext == ".md" || ext == ".txt" {
			n++
		}
		return nil
	})
	return n
}
