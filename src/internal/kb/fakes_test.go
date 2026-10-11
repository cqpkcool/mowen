package kb

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// 测试替身。核心层要判的三件事（环境没就位怎么说、嵌入失败保不保旧向量、重灌翻不翻倍）
// 在没有 ONNX 权重和没有 Qdrant 的机器上都得能跑完整条链路，否则 A4~A6 只能靠真机手点。
//
// 两份替身都带「调用顺序审计」（calls / 切片留痕）：这条链路上有一批口径是**顺序**的
// （先删旧向量再写新的、向量写完才落台账），只看最终状态判不出来。

// fakeEmbedder 是可安排的嵌入引擎。
type fakeEmbedder struct {
	name      string
	dim       int
	avail     bool
	why       string
	mu        sync.Mutex
	queried   []string
	passed    []string
	failQuery error
	failPass  error
	// mediaAvail 是否支持媒体（false＝模拟「只装了主模型、没装编码器」）。
	// 默认 true：让它与真实部署同形，媒体那条链在普通入库测试里就是通的。
	mediaAvail bool
	mediaCalls []MediaKind
	failMedia  error
	// overrideQuery/overridePass 非 nil 时按这份返回，用来造「实现类违约」的形状
	// （条数不符 / 维度不符）——Service 必须报死而不是拿半条向量去检索。
	overrideQuery [][]float32
	overridePass  [][]float32
}

func newFakeEmbedder(dim int) *fakeEmbedder {
	return &fakeEmbedder{name: "fake-gemma", dim: dim, avail: true, mediaAvail: true}
}

func (e *fakeEmbedder) Name() string   { return e.name }
func (e *fakeEmbedder) Dim() int       { return e.dim }
func (e *fakeEmbedder) MaxTokens() int { return 2048 }

func (e *fakeEmbedder) Available() (bool, string) {
	if e.avail {
		return true, ""
	}
	if strings.TrimSpace(e.why) == "" {
		return false, "假引擎：未安排原因"
	}
	return false, e.why
}

func (e *fakeEmbedder) EmbedQueries(texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queried = append(e.queried, texts...)
	if e.failQuery != nil {
		return nil, e.failQuery
	}
	if e.overrideQuery != nil {
		out := e.overrideQuery
		e.overrideQuery = nil
		return out, nil
	}
	return e.vecs(texts), nil
}

func (e *fakeEmbedder) EmbedPassages(texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.passed = append(e.passed, texts...)
	if e.failPass != nil {
		return nil, e.failPass
	}
	if e.overridePass != nil {
		out := e.overridePass
		e.overridePass = nil
		return out, nil
	}
	return e.vecs(texts), nil
}

// MediaAvailable / EmbedMedia 让假引擎也满足 kb.MediaEmbedder，于是入库那条媒体链路
// 能在测试里跑完（不需要真加载 284MB 的编码器权重）。
//
// mediaAvail=false 是「装了模型但没装编码器」那档的替身：这一档最容易写错成 failed
// （把可选能力的缺失升级成整库 error），所以有一条专门的测试钉着它。
func (e *fakeEmbedder) MediaAvailable() (bool, string) {
	if e.mediaAvail {
		return true, ""
	}
	return false, "假引擎：未安排媒体能力（模拟「没装 vision/audio 编码器」那档）"
}

func (e *fakeEmbedder) EmbedMedia(in MediaInput) ([]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mediaCalls = append(e.mediaCalls, in.Kind)
	if err := in.Validate(); err != nil {
		return nil, err
	}
	if e.failMedia != nil {
		return nil, e.failMedia
	}
	v := make([]float32, e.dim)
	for j := range v {
		v[j] = float32((len(in.Image) + len(in.Audio) + len(in.Frames)*13 + j*7) % 97)
	}
	return v, nil
}

// vecs 给每段文本一条确定性的向量：内容不同向量就不同，长度恒为 Dim。
func (e *fakeEmbedder) vecs(texts []string) [][]float32 {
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

func (e *fakeEmbedder) channels() (q, p []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.queried...), append([]string(nil), e.passed...)
}

// searchReq 一次检索请求的入参，供测试判「topK/minScore 到底传下去了没有」。
type searchReq struct {
	kbID     string
	topK     int
	minScore float64
	dim      int
}

// fakeStore 是内存向量库：Upsert 按点 id 覆盖（与 Qdrant 同语义，这是幂等的根），
// 并留下调用顺序，用于判「先删后写」和「台账排在向量之后」。
type fakeStore struct {
	mu      sync.Mutex
	nameStr string
	avail   bool
	why     string
	calls   []string
	pts     map[string]Point

	ensureDims []int
	ensureErr  error
	upsertErr  error
	searchErr  error
	reqs       []searchReq
	closeCount int
	closeErr   error
}

func newFakeStore() *fakeStore {
	return &fakeStore{nameStr: "fake-qdrant", avail: true, pts: map[string]Point{}}
}

func (s *fakeStore) Name() string { return s.nameStr }

func (s *fakeStore) Available() (bool, string) {
	if s.avail {
		return true, ""
	}
	if strings.TrimSpace(s.why) == "" {
		return false, "假向量库：未安排原因"
	}
	return false, s.why
}

func (s *fakeStore) record(call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
}

func (s *fakeStore) EnsureCollection(ctx context.Context, dim int) error {
	s.record(fmt.Sprintf("ensure:%d", dim))
	s.mu.Lock()
	s.ensureDims = append(s.ensureDims, dim)
	err := s.ensureErr
	s.mu.Unlock()
	return err
}

func (s *fakeStore) Upsert(ctx context.Context, points []Point) error {
	s.record(fmt.Sprintf("upsert:%d", len(points)))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.upsertErr != nil {
		return s.upsertErr
	}
	if s.pts == nil {
		s.pts = map[string]Point{}
	}
	for _, p := range points {
		s.pts[p.ID] = p
	}
	return nil
}

func (s *fakeStore) DeleteByDoc(ctx context.Context, kbID, docID string) (int, error) {
	s.record("delete:" + docID)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, p := range s.pts {
		if p.Payload.KBID == kbID && p.Payload.DocID == docID {
			delete(s.pts, id)
			n++
		}
	}
	return n, nil
}

// DeletePoints 按点 id 精确删（与真实现类同契约：只删点名的这几块，其余块的 id 不动）。
// 记录成 "deletepoints:<docID>:n" 而不是单靠数量——测试要靠它判「删单块没有连带把整篇重嵌」。
func (s *fakeStore) DeletePoints(ctx context.Context, kbID string, ids []string) (int, error) {
	s.record(fmt.Sprintf("deletepoints:%s:%d", kbID, len(ids)))
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(kbID) == "" {
		return 0, fmt.Errorf("假向量库：拒绝空 kb_id")
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("假向量库：拒绝空点清单（删 0 块也算成功的形状）")
	}
	n := 0
	for _, id := range ids {
		if p, ok := s.pts[id]; ok && p.Payload.KBID == kbID {
			delete(s.pts, id)
			n++
		}
	}
	return len(ids), nil
}

// SetPointPayload 只换 payload、保留原点上的向量（与真实现类同一契约：这一条不重嵌）。
// 记录成 "setpayload:<id>"，测试靠它判「只改标签」那一条确实没走 Upsert（走 Upsert 会连向量一起覆盖）。
// 点不存在时拒绝——真机那一条 set-payload 到不存在的 id 是静默无操作，而替身必须让「改了个不存在的块」响。
func (s *fakeStore) SetPointPayload(ctx context.Context, kbID, pointID string, payload Payload) error {
	s.record("setpayload:" + pointID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(kbID) == "" {
		return fmt.Errorf("假向量库：拒绝空 kb_id")
	}
	p, ok := s.pts[pointID]
	if !ok {
		return fmt.Errorf("假向量库：点 %s 不存在（set-payload 打到了没落点的 id）", pointID)
	}
	p.Payload = payload // 换业务字段
	// p.Vector 保持不动：这一条的意义就是「不重嵌」，向量必须留着原点那份。
	s.pts[pointID] = p
	return nil
}

// ListByDoc 按 (kb_id, doc_id) 取回块并**按 chunk_idx 升序**返回（与真实现类同一份契约：
// 本机 Qdrant 的 scroll 回的是点 id 序，排序是实现类的责任，所以下面的乱序入库就是那一刀的靶子）。
// allPoints 取出库里全部点（按块序号排），供媒体入库那几条测试核对 payload。
func (s *fakeStore) allPoints() []Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Point, 0, len(s.pts))
	for _, p := range s.pts {
		q := p
		q.Vector = nil
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Payload.SourceName != out[j].Payload.SourceName {
			return out[i].Payload.SourceName < out[j].Payload.SourceName
		}
		return out[i].Payload.ChunkIdx < out[j].Payload.ChunkIdx
	})
	return out
}

func (s *fakeStore) ListByDoc(ctx context.Context, kbID, docID string) ([]Point, error) {
	s.record("list:" + docID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(docID) == "" {
		return nil, fmt.Errorf("假向量库：拒绝空 doc_id（整库扫描的形状）")
	}
	var out []Point
	for _, p := range s.pts {
		if p.Payload.KBID == kbID && p.Payload.DocID == docID {
			q := p
			q.Vector = nil
			out = append(out, q)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Payload.ChunkIdx < out[j].Payload.ChunkIdx })
	return out, nil
}

func (s *fakeStore) Search(ctx context.Context, kbID string, vector []float32, topK int, minScore float64) ([]Hit, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, searchReq{kbID: kbID, topK: topK, minScore: minScore, dim: len(vector)})
	err := s.searchErr
	all := make([]Point, 0, len(s.pts))
	for _, p := range s.pts {
		if p.Payload.KBID == kbID {
			all = append(all, p)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// 分数按块序号递减，保证 topK 截掉的是「尾部那块」，测试能量出旋钮真的生效。
	sort.Slice(all, func(i, j int) bool { return all[i].Payload.ChunkIdx < all[j].Payload.ChunkIdx })
	var out []Hit
	for i, p := range all {
		score := 0.9 - float64(i)*0.01
		if score < minScore {
			continue
		}
		if len(out) >= topK {
			break
		}
		out = append(out, Hit{Score: score, Payload: p.Payload})
	}
	return out, nil
}

func (s *fakeStore) Count(ctx context.Context, kbID string) (int, error) {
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

func (s *fakeStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCount++
	return s.closeErr
}

func (s *fakeStore) callLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *fakeStore) pointCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pts)
}

func (s *fakeStore) searchReqs() []searchReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]searchReq(nil), s.reqs...)
}

// texts 返回库里全部块的正文（排序后），用于判「重灌没有把点翻倍、旧尾部块已被删掉」。
func (s *fakeStore) texts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.pts))
	for _, p := range s.pts {
		out = append(out, fmt.Sprintf("%s#%d:%s", p.Payload.DocID, p.Payload.ChunkIdx, p.Payload.Text))
	}
	sort.Strings(out)
	return out
}
