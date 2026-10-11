package nodes

// 知识库检索节点的夹具：真 SQLite 台账 + 假嵌入引擎 + 假向量库。
//
// 替身走 kb 的注册表注入（ReplaceCtorsForTest），被测路径与生产一字不差：Service 照样按注册表
// 选型、照样问 Available()、照样跑完整条「扫描 → 切块 → 嵌入 → 写向量 → 落台账 → 检索」。
//
// 台账用真库而不是替身：knowledge_bases 的 worker_id 挂着外键，节点那句「读不到台账」只有真库
// 证得清；而入库那半条链路本来就要一个真目录——替身只能证「函数被叫过」，证不了「N 篇 / M 块」
// 这两个数字。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// knEmbedder 确定性假引擎：内容不同向量就不同，维度取自构造（集合维度由引擎决定，不是配置项）。
type knEmbedder struct {
	dim     int
	mu      sync.Mutex
	queried []string
	passed  []string
}

func (e *knEmbedder) Name() string              { return "假嵌入" }
func (e *knEmbedder) Dim() int                  { return e.dim }
func (e *knEmbedder) MaxTokens() int            { return 2048 }
func (e *knEmbedder) Available() (bool, string) { return true, "" }

func (e *knEmbedder) vecs(texts []string) [][]float32 {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, e.dim)
		for j := range v {
			v[j] = float32((len(t) + j*7) % 97)
		}
		out[i] = v
	}
	return out
}

func (e *knEmbedder) EmbedQueries(texts []string) ([][]float32, error) {
	e.mu.Lock()
	e.queried = append(e.queried, texts...)
	e.mu.Unlock()
	return e.vecs(texts), nil
}

func (e *knEmbedder) EmbedPassages(texts []string) ([][]float32, error) {
	e.mu.Lock()
	e.passed = append(e.passed, texts...)
	e.mu.Unlock()
	return e.vecs(texts), nil
}

// queryLog 查询侧收过的文本。节点走错通道（拿 EmbedPassages 去编码查询）时这里就是空的，
// 而检索照样返回结果——只有这一格能看出它悄悄滑进了另一条通道。
func (e *knEmbedder) queryLog() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.queried...)
}

// knSearchReq 一次检索的入参留痕：topK / minScore 到底传没传下去，只有在这里量得出来。
type knSearchReq struct {
	kbID     string
	topK     int
	minScore float64
}

// knStore 内存向量库。分数按召回名次递减，于是 topK 截掉的一定是尾部那块。
type knStore struct {
	mu        sync.Mutex
	avail     bool
	why       string
	pts       []kb.Point
	reqs      []knSearchReq
	searchErr error
}

func newKnStore() *knStore { return &knStore{avail: true} }

func (s *knStore) Name() string { return "假向量库" }

func (s *knStore) Available() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.avail {
		return true, ""
	}
	return false, s.why
}

// setUnavailable 摆出「环境没就位」的形状：Service 必须把它报成错误，
// 而不是让节点拿 0 条召回去表达它。
func (s *knStore) setUnavailable(why string) {
	s.mu.Lock()
	s.avail, s.why = false, why
	s.mu.Unlock()
}

func (s *knStore) EnsureCollection(ctx context.Context, dim int) error { return nil }

func (s *knStore) Upsert(ctx context.Context, points []kb.Point) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range points {
		replaced := false
		for i := range s.pts {
			if s.pts[i].ID == p.ID {
				s.pts[i] = p
				replaced = true
				break
			}
		}
		if !replaced {
			s.pts = append(s.pts, p)
		}
	}
	return nil
}

func (s *knStore) DeleteByDoc(ctx context.Context, kbID, docID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]kb.Point, 0, len(s.pts))
	n := 0
	for _, p := range s.pts {
		if p.Payload.KBID == kbID && p.Payload.DocID == docID {
			n++
			continue
		}
		kept = append(kept, p)
	}
	s.pts = kept
	return n, nil
}

// DeletePoints 按点 id 精确删掉若干块（面板逐块删除 / 删除所选），返回删掉的数量。
// 与真实现类同契约：只删点名的这几块，其余块的 id 不动。
func (s *knStore) DeletePoints(ctx context.Context, kbID string, ids []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		want[id] = struct{}{}
	}
	kept := make([]kb.Point, 0, len(s.pts))
	n := 0
	for _, p := range s.pts {
		if p.Payload.KBID == kbID {
			if _, ok := want[p.ID]; ok {
				n++
				continue
			}
		}
		kept = append(kept, p)
	}
	s.pts = kept
	return n, nil
}

// SetPointPayload 只替换某一点的 payload 业务字段、不动向量（面板「只改标签」那一档）。
// pointID 或 kbID 为空必须拒绝；命中才改，未命中静默不报错。
func (s *knStore) SetPointPayload(ctx context.Context, kbID, pointID string, payload kb.Payload) error {
	if kbID == "" || pointID == "" {
		return fmt.Errorf("SetPointPayload: kbID 或 pointID 为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.pts {
		if s.pts[i].Payload.KBID == kbID && s.pts[i].ID == pointID {
			s.pts[i].Payload = payload
			return nil
		}
	}
	return nil
}

// ListByDoc 逐块读回：按块序号升序，不回向量（与真实现类同一份契约）。
// 本替身不会被 kn 节点用到——它存在只是为了让 knStore 继续满足 kb.VectorStore。
func (s *knStore) ListByDoc(ctx context.Context, kbID, docID string) ([]kb.Point, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []kb.Point
	for _, p := range s.pts {
		if p.Payload.KBID == kbID && p.Payload.DocID == docID {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Payload.ChunkIdx < out[j].Payload.ChunkIdx })
	return out, nil
}

func (s *knStore) Search(ctx context.Context, kbID string, vector []float32, topK int, minScore float64) ([]kb.Hit, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, knSearchReq{kbID: kbID, topK: topK, minScore: minScore})
	err := s.searchErr
	all := make([]kb.Point, 0, len(s.pts))
	for _, p := range s.pts {
		if p.Payload.KBID == kbID {
			all = append(all, p)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// 名次按块序号排：一篇文档一块时等价于写入顺序，多块时与真库的「同篇相邻」一致。
	sort.SliceStable(all, func(i, j int) bool { return all[i].Payload.ChunkIdx < all[j].Payload.ChunkIdx })
	var out []kb.Hit
	for i, p := range all {
		score := 0.9 - float64(i)*0.05
		if score < minScore {
			continue
		}
		if topK > 0 && len(out) >= topK {
			break
		}
		out = append(out, kb.Hit{Score: score, Payload: p.Payload})
	}
	return out, nil
}

func (s *knStore) Count(ctx context.Context, kbID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, p := range s.pts {
		if p.Payload.KBID == kbID {
			n++
		}
	}
	return n, nil
}

func (s *knStore) Close() error { return nil }

func (s *knStore) searchReqs() []knSearchReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]knSearchReq(nil), s.reqs...)
}

func (s *knStore) points() []kb.Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]kb.Point(nil), s.pts...)
}

// knEnv 一次用例的环境。
type knEnv struct {
	svc   *kb.Service
	embed *knEmbedder
	store *knStore
	db    *impl.DataStore
	dir   string
}

// newKnEnv 起一份可用的知识库环境，并把进程级服务换成它（用例结束自动还原）。
// docs 是「文件名 → 正文」，文件名必须落在扫描白名单内（.md / .txt）。
//
// 这一份不接数据根（WorkspaceRoot 为空），所以「两格必填都留空」在这套夹具里推不出缺省目录——
// 要量缺省那一条链用 newKnEnvWorkspace，它只多递一个工作区。
func newKnEnv(t *testing.T, docs map[string]string) *knEnv {
	t.Helper()
	return newKnEnvWorkspace(t, docs, "")
}

// newKnEnvWorkspace 同上，另外把配置里的数据根工作区接成 workspace——那是「目录那一格留空」
// 时 Service 推导缺省目录的唯一基准（真实进程里由装配点从 ConfigService.Workspace() 递进来）。
func newKnEnvWorkspace(t *testing.T, docs map[string]string, workspace string) *knEnv {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatalf("建测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	// worker 行是 knowledge_bases.worker_id 的外键目标，缺了它整库入库会死在约束上。
	if _, e := ds.DB().Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','worker-w1',1000,1000)`); e != nil {
		t.Fatalf("建 worker 行失败: %v", e)
	}
	dir := t.TempDir()
	for name, body := range docs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("写测试文档 %s 失败: %v", name, err)
		}
	}
	e := &knEmbedder{dim: 8}
	st := newKnStore()
	t.Cleanup(kb.ReplaceCtorsForTest(func(kb.Config) kb.Embedder { return e },
		func(kb.Config) (kb.VectorStore, error) { return st, nil }))
	cfg := kb.DefaultConfig()
	cfg.WorkspaceRoot = workspace
	svc := kb.NewService(cfg, kb.NewSqliteMeta(ds.DB(), nil))
	t.Cleanup(kb.ReplaceSharedForTest(svc))
	return &knEnv{svc: svc, embed: e, store: st, db: ds, dir: dir}
}

// setBaseStatus 改台账里这个库的 status，用来造「上次入库整体失败」那一格。
// 走 SQL 而不是 Meta 接口：error/empty 两态在正常流程里只有真灌失败才会出现，
// 测试里直接把账面摆成那个形状，判的是节点读它的那一支。
func (e *knEnv) setBaseStatus(t *testing.T, name, status string) {
	t.Helper()
	res, err := e.db.DB().Exec(`UPDATE knowledge_bases SET status=? WHERE worker_id='w1' AND name=?`, status, name)
	if err != nil {
		t.Fatalf("改库状态失败: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("改库状态影响 %d 行，期望 1（库名或 worker 对不上，用例的锚点漂了）", n)
	}
}

// knCtx 构造 knowledge 节点的执行上下文；cfgJSON 是本节点的 work_config。
func knCtx(cfgJSON string) *NodeContext {
	lastOut := "上游产出：退货政策怎么说"
	var lastJudge *Judgment
	lastTC := []model.ToolCall{}
	calls := 0
	inject := ""
	return &NodeContext{
		Node: &loopdao.LoopNode{
			ID: "n_kb", Type: loopdao.LoopNodeKnowledge, TaskDesc: "知识库检索",
			WorkConfigJSON: cfgJSON,
		},
		NodeRun:       &loopdao.LoopNodeRun{RunID: "run", NodeID: "n_kb"},
		Run:           &loopdao.LoopRun{ID: "run"},
		Host:          &daosvc.Worker{ID: "w1", Name: "worker-w1"},
		Req:           &agentsvc.AgentRequest{},
		Task:          "用户原话：退货政策怎么说",
		LastOutput:    &lastOut,
		LastJudge:     &lastJudge,
		LastToolCalls: &lastTC,
		PendingInject: &inject,
		Calls:         &calls,
	}
}

// knCfg 拼一枚 work_config：只放明说的键，其余留空＝继承全局默认。
// 值一律过 strconv.Quote——Windows 上的目录名带反斜杠，手拼 JSON 会把 \ 当转义符吃掉。
func knCfg(pairs ...string) string {
	var sb strings.Builder
	sb.WriteString("{")
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(strconv.Quote(pairs[i]) + ":" + strconv.Quote(pairs[i+1]))
	}
	sb.WriteString("}")
	return sb.String()
}

// knExec 跑一次节点。本节点的错误一律走 finish="error" + MarkError，不往外抛 error——
// 抛出去会被引擎当成「执行器 bug」而不是「这一格报了错」。
func knExec(t *testing.T, ctx *NodeContext) (string, string) {
	t.Helper()
	out, finish, err := (&KnowledgeExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("Execute 返回了 error（期望走 finish=error 而不是抛错）: %v", err)
	}
	return out, finish
}

// knTrace 读落库那一格知识域追踪（三处出口之一，另两处是 error_msg 与返回的 finish）。
func knTrace(t *testing.T, ctx *NodeContext) jsonx.Object {
	t.Helper()
	resp := jsonx.ParseObject(ctx.NodeRun.ResponseJSON)
	if resp == nil {
		t.Fatalf("node_run.response_json 不是对象：%q", ctx.NodeRun.ResponseJSON)
	}
	cell := resp.Obj("knowledge")
	if cell == nil {
		t.Fatalf("节点执行明细里没有 knowledge 那一格：%s", resp.JSON())
	}
	return cell
}
