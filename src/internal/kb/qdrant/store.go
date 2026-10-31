package qdrant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// Store kb.VectorStore 的 Qdrant 实现。
type Store struct {
	cfg kb.Config
	r   *rest
}

// upsertBatch 一次 PUT 的点数。
//
// 为什么分批：768 维 float32 序列化后每块约 6KB 文本，几百块一把提交会有几 MB 的请求体，
// 而 Qdrant 默认请求体上限并不宽（且中途失败要整批重来）。64 条一把是「一次请求装得下、
// 又不至于每块都发一次 HTTP」的折中。
const upsertBatch = 64

// New 构造向量库实现（工厂在 init 注册表里调它）。
//
// 构造时就地探一次 /readyz（1s 预算，不重试）：Available() 的答案必须来自真探测，
// 而不是「配置看着挺对」。探测失败不算构造失败——降级原因要由工厂收集后一并报给用户，
// 所以这里只把错误留在实例上，返回一个可用但不可用的 Store。
func New(c kb.Config) (kb.VectorStore, error) {
	base := strings.TrimSpace(c.QdrantBaseURL)
	if base == "" {
		return nil, fmt.Errorf("未配置向量库地址（ai.kb.qdrantBaseUrl 为空）")
	}
	r, err := newRest(base, c.QdrantAPIKey)
	if err != nil {
		return nil, err
	}
	s := &Store{cfg: c, r: r}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = r.probe(ctx)
	return s, nil
}

func (s *Store) Name() string { return "qdrant" }

// Available 每次调用都**现问**一次 /readyz（1s 预算，不带重试）。
//
// 2026-10-11 真机踩坑后改的：旧实现读的是构造期那一次 probe 落下的 s.r.ready——而 Store 在
// Service.StoreAt 里按地址缓存，第一次用它的时刻往往就是应用刚启动、Qdrant 还没拉起的那一刻。
// 从此这道闸永远关着：面板「库信息」每次现问答「运行中」，「文档块/检索/写入」却仍报
// 「端口上没有人在听」，怎么切页签、重启面板都救不回来（根因不在前端）。反过来那半边也在说谎：
// 构造期探通了、后来 Qdrant 停了，旧实现照样答「可用」，让写路径白撞一场连接错误。
// 现问走 check()（它刻意不写实例状态，天然并发安全），构造期那一次 probe 保留——
// 工厂装配时收集「为什么降级」仍要那份静态答案。
func (s *Store) Available() (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return s.r.check(ctx)
}

// collectionPath 集合级路径。集合名直接拼进 URL，所以必须先过一道校验：
// 含 '/'、'?' 或空白的名字会把路径切歪，症状是打到别的端点上返回 404，
// 而报错文案会指着「集合不存在」让人去建集合。
//
// 判据不在这里重写：那是 kb.CheckCollectionName 那一份（全仓唯一出处，面板那十条出口共用它），
// 这里原先内联的那张标点表是它的第二份副本，两处一起改才对得齐——而 2026-10-12 往那道闸里
// 补两枚引号时，这份副本正好没跟着改（表现是「面板上建不出这种名字、配置里却能用它打 URL」）。
// 空名那一格留着单独判：它要的是「配置没填」这一档语义（Unavailable，界面上画成环境没就位），
// 与「名字非法」那档（Refusal，400 一句原话）不是一个错误类型。
func (s *Store) collectionPath(suffix string) (string, error) {
	name := strings.TrimSpace(s.cfg.Collection)
	if name == "" {
		return "", kb.Unavailable("向量库集合名未配置（ai.kb.collection 为空）")
	}
	if err := kb.CheckCollectionName(name); err != nil {
		return "", err
	}
	return "/collections/" + name + suffix, nil
}

// EnsureCollection 幂等建集合；已存在但维度不符时报错，绝不自动重建。
//
// 为什么维度不符必须报错而不是「删了重建」：重建会连整库向量一起抹掉，
// 而那在 Qdrant 侧是不可逆的——用户只是换了个嵌入模型，不该因此丢掉全部知识库。
// 正确的做法是新建一个集合名（配置里改 ai.kb.collection），旧数据留着。
func (s *Store) EnsureCollection(ctx context.Context, dim int) error {
	if dim <= 0 {
		return fmt.Errorf("嵌入引擎给出的向量维度非法: %d", dim)
	}
	path, err := s.collectionPath("")
	if err != nil {
		return err
	}
	code, body, err := s.r.do(ctx, http.MethodGet, path, nil, maxAttempts)
	if err != nil {
		return err
	}
	switch code {
	case http.StatusNotFound:
		if err := s.createCollection(ctx, path, dim); err != nil {
			return err
		}
	case http.StatusOK:
		// 路径是 result.config.params.vectors，不是 result.params.vectors（本机 1.19.2 实测回包）。
		// 以前少写一层 config，json.Unmarshal 不报错、Size 安静地留零值，
		// 于是**任何**已存在的集合都会被判成「库里是 0 维」而拒绝入库——第一次建库能过，之后永久卡死。
		// 这一格只有真服务端能抓：httptest 夹具当年是按同一个错路径造的 body，两边一起错就一直绿。
		var resp struct {
			Result struct {
				Config struct {
					Params struct {
						Vectors struct {
							Size     int    `json:"size"`
							Distance string `json:"distance"`
						} `json:"vectors"`
					} `json:"params"`
				} `json:"config"`
			} `json:"result"`
		}
		if e := json.Unmarshal(body, &resp); e != nil {
			return fmt.Errorf("解析集合信息失败: %w", e)
		}
		size := resp.Result.Config.Params.Vectors.Size
		// 取不到维度＝回包形状不是本函数认的那一种（服务端换版本、或这份回包被代理改写过）。
		// 必须单独说一句：把它当「库里是 0 维」报出去，用户会照那句去换集合名，
		// 而换完还是 0 维——真问题（解析路径与服务端形状分叉）就被这句误导盖住了。
		if size <= 0 {
			return fmt.Errorf("从集合 %s 的回包里读不出向量维度（期望 result.config.params.vectors.size），"+
				"这份服务端响应的形状与本函数认的不一致；原始回包：%s",
				s.cfg.Collection, snippet(body))
		}
		if size != dim {
			return fmt.Errorf("集合 %s 已存在但维度不符：库里是 %d，当前嵌入引擎给的是 %d；"+
				"请改 ai.kb.collection 换一个集合名重新入库（旧集合保留不动）",
				s.cfg.Collection, size, dim)
		}
		if d := resp.Result.Config.Params.Vectors.Distance; d != "" && !strings.EqualFold(d, "Cosine") {
			return fmt.Errorf("集合 %s 的距离度量是 %s，而知识库按 Cosine 打分（minScore 的口径来自它）；"+
				"请换一个集合名", s.cfg.Collection, d)
		}
	default:
		return statusErr(http.MethodGet, path, code, body)
	}
	return s.ensureKbIndex(ctx, path)
}

func (s *Store) createCollection(ctx context.Context, path string, dim int) error {
	body := map[string]any{
		"vectors": map[string]any{"size": dim, "distance": "Cosine"},
	}
	code, resp, err := s.r.put(ctx, path, body, nil)
	if err != nil {
		return err
	}
	// 409 = 并发下另一个入库任务刚建好它：目标状态已达成，按成功处理。
	if code != http.StatusOK && code != http.StatusCreated && code != http.StatusConflict {
		return statusErr(http.MethodPut, path, code, resp)
	}
	return nil
}

// ensureKbIndex 给 kb_id 建字段索引。
//
// 没有它，每次召回都要对全库做过滤扫描。本机库也许几千条看不出来，
// 但「按库过滤」是这块的默认查询形状，索引属于结构要求而不是性能优化。
//
// 请求体的键名是 **1.19.2 实测**钉的（本机 qdrant 版本见 §2.4）：`field_name` + `field_schema`。
// 早期这里写的是 `field` + `data_type`，服务端答的是
// 「Format error in JSON body: missing field `field_name`」——那份 httptest 夹具按同一个错写法断言，
// 于是单测一路绿到第一次真入库（A3）才炸出来。键名换成别的写法（含 `field_schema` 对象形式）
// 服务端照收，但只有这一种形状是被量过的，别凭印象改。
func (s *Store) ensureKbIndex(ctx context.Context, collectionPath string) error {
	path := collectionPath + "/index"
	body := map[string]any{"field_name": "kb_id", "field_schema": "keyword"}
	code, resp, err := s.r.put(ctx, path, body, nil)
	if err != nil {
		return err
	}
	// 索引已存在时是 200 acknowledged（本机重复调用实测），409 一并放过：目标状态都已达成。
	if code != http.StatusOK && code != http.StatusCreated && code != http.StatusAccepted && code != http.StatusConflict {
		return statusErr(http.MethodPut, path, code, resp)
	}
	return nil
}

// Upsert 批量写入。点 id 由 kb.PointID 确定性推出，所以同一批重放即覆盖（幂等，判据 A6）。
//
// 方法必须是 **PUT**：本机 qdrant 1.19.2 上 `POST /collections/{name}/points` 是**按 id 读点**的
// 端点（缺 `ids` 直接 400「missing field `ids`」），写入口是 `PUT /collections/{name}/points`。
// 早先这里发的是 POST，httptest 夹具也按 POST 记调用——两边共享同一个假想路由，
// 于是「从来没往真库写过任何一个点」这件事，单测一路绿到 A3 第一次真入库。
// （`PUT /points/upsert` 在这份构建上是 404，别照着新版文档改过去。）
func (s *Store) Upsert(ctx context.Context, points []kb.Point) error {
	if len(points) == 0 {
		return nil
	}
	path, err := s.collectionPath(queryPath("/points", map[string]string{"wait": "true"}))
	if err != nil {
		return err
	}
	for start := 0; start < len(points); start += upsertBatch {
		end := start + upsertBatch
		if end > len(points) {
			end = len(points)
		}
		code, resp, err := s.r.put(ctx, path, map[string]any{"points": toWire(points[start:end])}, nil)
		if err != nil {
			return err
		}
		if code < 200 || code >= 300 {
			return statusErr(http.MethodPut, path, code, resp)
		}
	}
	return nil
}

// DeleteByDoc 删掉一篇文档的全部块，返回删除条数。
//
// 用 filters 而不是 scroll+逐个删：一次请求完成，且删除范围由 (kb_id, doc_id) 两个键锁死，
// 结构上不可能波及其他文档——前提是 doc_id 真的有值，所以这里就地拒空串：
// 空的 doc_id 会让过滤降成「只按库」，一次重灌把整库向量带走，而服务端回的是一句正常的确认。
// 台账侧的哈希照旧前进，下一轮增量还以为一切正常。
//
// 条数是**删之前先数**出来的：本机 qdrant 1.19.2 的 delete-by-filter 回包是
// `{"result":{"operation_id":7,"status":"completed"}}`——没有 deleted 这一列。
// 早先这里读 `resp.result.deleted`，于是接口承诺的「删了几条」永远是 0；而 httptest 夹具
// 按同一个假想形状写了 `{"result":{"deleted":3}}`，两边共享同一个错就一直绿（同 §8.2 那条教训）。
// 删除带 wait=true，所以删前那份过滤计数就是被删掉的条数。
func (s *Store) DeleteByDoc(ctx context.Context, kbID, docID string) (int, error) {
	if strings.TrimSpace(docID) == "" {
		return 0, fmt.Errorf("按篇删除必须有 doc_id（空 doc_id 会把集合 %s 里整库的点全删掉）",
			strings.TrimSpace(s.cfg.Collection))
	}
	filter := mustFilter(kbID, docID)
	deleted, err := s.countBy(ctx, filter)
	if err != nil {
		return 0, err
	}
	path, err := s.collectionPath(queryPath("/points/delete", map[string]string{"wait": "true"}))
	if err != nil {
		return 0, err
	}
	if err := s.r.post(ctx, path, map[string]any{"filter": filter}, nil); err != nil {
		return 0, err
	}
	return deleted, nil
}

// DeletePoints 按点 id 精确删块（面板逐块删除 / 删除所选），返回传入的 id 数。
//
// 形状与 DeleteByDoc 分开是有意的：那一头按 (kb_id, doc_id) 过滤整篇删，这一头只删选中的那几块，
// 保住同一篇其余块的确定性 id 不动（否则删中间一块会把后面的块挪位、并触发整篇重嵌）。
//
// 计数用「传入的 id 数」而不是「删前先数」：delete-by-ids 的回包（本机 1.19.2）与按过滤删同形
// ——只有 operation_id/status、没有 deleted 列，所以这里拿不到服务端真实的落点删除数。
// 传进来的 id 全部来自刚刚 ListByDoc 回给面板的那一批（都属于这篇这个库），落点必存在；
// 撞上「列完之后被别处删掉」的极窄窗口时 Qdrant 仍回成功、多计的只是那几块——
// 面板删完紧接着会重读一次列表，画的是向量库的现值，不依赖这个返回值，故不为此再发一次 count。
//
// 空 kbID 拒绝（与整域「空过滤＝整库」那条款一致：虽然 delete-by-ids 本身按 id 定位、不带库过滤，
// 但 kbID 是这一族所有写侧的归属锚点，缺它说明接线掉了，绝不能当「删这些 id 就行」放过去）；
// 空 ids 拒绝（那是「一次删除什么都没删」却报成功的假绿形状）。id 里含空串一并拒。
func (s *Store) DeletePoints(ctx context.Context, kbID string, ids []string) (int, error) {
	if strings.TrimSpace(kbID) == "" {
		return 0, fmt.Errorf("按块删除必须有 kb_id（缺失说明归属那一头掉了，这一族不接受不带库锚点的删除）")
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("按块删除至少要点名一枚块 id（空清单不该报成「删了 0 块的成功」）")
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return 0, fmt.Errorf("按块删除收到一枚空的点 id：多半是前端把未选中的行也发了过来")
		}
	}
	path, err := s.collectionPath(queryPath("/points/delete", map[string]string{"wait": "true"}))
	if err != nil {
		return 0, err
	}
	// 显式点 id 那一格在 delete 端点上叫 `points`（与 set-payload 同列），不是 `ids`。
	// 拿 `ids` 发本机 1.19.2 直接 400、计数纹丝不动；换成 `points` 才 200 且真把点摘掉——
	// 两把写法都在 live Qdrant 上逐条量过，别让「它看起来像是同义词」把这格蒙过去。
	// 显式点 id 那一格在 delete 端点上叫 `points`（与 set-payload 同列），不是 `ids`。
	// 拿 `ids` 发本机 1.19.2 直接 400、计数纹丝不动；换成 `points` 才 200 且真把点摘掉——
	// 两把写法都在 live Qdrant 上逐条量过，别让「它看起来像是同义词」把这格蒙过去。
	if err := s.r.post(ctx, path, map[string]any{"points": ids}, nil); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// SetPointPayload 只替换一枚点的 payload、不动向量（面板「只改标签」那一档走这里）。
//
// 端点是 POST /collections/{name}/points/payload?wait=true，请求体 {payload:<摊平的业务字段>, points:[id]}：
// 这一条与 Upsert 的区别承重——Upsert 必须带 vector（不带就是拿零向量覆盖，那一块的召回从此漂移），
// 而只改标签时正文一个字没动、向量算出来还是同一份，重发一次 ONNX 纯属白等。
// payload 那一格必须**摊平到业务字段本身**（与 Upsert 里 wirePoint 挂在 "payload" 键下的那一份同形，
// 键即 Payload 的 json tag），不是再套一层 {"payload":...}——服务端把 set-payload 的 body.payload
// 逐键覆盖进点的现有 payload，多套一层就会得到 payload.payload 这么一格没人读的字段。
//
// kbID/pointID 任一为空就地拒：空 pointID 那一条 set-payload 请求体里 points 会缺锚，
// 而 Qdrant 对它究竟是「什么都没改」还是报错并不由我们保证——这一族的写侧不接受没点名落点的调用。
// 走 post（带重试，与其余写侧一致）：改标签是用户显式按下保存，一次网络抖动值得重试而不是当场报错。
func (s *Store) SetPointPayload(ctx context.Context, kbID, pointID string, payload kb.Payload) error {
	if strings.TrimSpace(kbID) == "" {
		return fmt.Errorf("改点 payload 必须有 kb_id（这一族写侧的归属锚点，缺它说明接线掉了）")
	}
	if strings.TrimSpace(pointID) == "" {
		return fmt.Errorf("改点 payload 必须点名一枚块 id（空 id 的 set-payload 落不到任何已知点）")
	}
	// 业务字段整组从 Payload 现推：与 Upsert 落进库的那一份共享同一个结构体，
	// 不会出现「upsert 写了 tags、set-payload 漏了 tags」这种两把尺子。
	flat, err := payloadMap(payload)
	if err != nil {
		return err
	}
	path, err := s.collectionPath(queryPath("/points/payload", map[string]string{"wait": "true"}))
	if err != nil {
		return err
	}
	return s.r.post(ctx, path, map[string]any{"payload": flat, "points": []string{pointID}}, nil)
}

// payloadMap 把一份 Payload 摊平成 set-payload 端点认的那一份 map（键 = json tag）。
// 走 marshal→unmarshal 而不是手写一遍字段：手写就是第二处「Payload 有哪些键」的出处，
// 给 Payload 加一列（本轮的 Tags 正是这么加进来的）时 set-payload 会照旧落旧那几列而 upsert 落新，
// 两条写路对同一块给出的字段就分叉了。
func payloadMap(p kb.Payload) (map[string]any, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("序列化点业务字段失败: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("解析点业务字段失败: %w", err)
	}
	return m, nil
}

// Search 按 kb_id 过滤的向量召回。
//
// 走 /points/query 而不是 /points/search：后者在新版 Qdrant 上是兼容层，
// 1.19 的推荐面是前者，且 score_threshold 在两个面上的字段名不同（这里按 query 的形状写）。
func (s *Store) Search(ctx context.Context, kbID string, vector []float32, topK int, minScore float64) ([]kb.Hit, error) {
	if len(vector) == 0 {
		return nil, fmt.Errorf("检索向量为空")
	}
	if topK <= 0 {
		topK = 5
	}
	path, err := s.collectionPath("/points/query")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"query":           vector,
		"limit":           topK,
		"with_payload":    true,
		"score_threshold": minScore,
		"filter":          mustFilter(kbID, ""),
	}
	var resp struct {
		Result struct {
			Points []struct {
				Score   float64    `json:"score"`
				Payload kb.Payload `json:"payload"`
			} `json:"points"`
		} `json:"result"`
	}
	if err := s.r.post(ctx, path, body, &resp); err != nil {
		return nil, err
	}
	out := make([]kb.Hit, 0, len(resp.Result.Points))
	for _, p := range resp.Result.Points {
		out = append(out, kb.Hit{Score: p.Score, Payload: p.Payload})
	}
	return out, nil
}

// Count 某库当前块数。exact=false 走估算（本机量级下与精确值一致，但快得多）。
func (s *Store) Count(ctx context.Context, kbID string) (int, error) {
	return s.countBy(ctx, mustFilter(kbID, ""))
}

// scrollPage 一次 /points/scroll 的取回条数，scrollMaxPages 是一篇允许翻的页数上限。
//
// 上限存在的理由不是「怕慢」而是「不许静默少给」：一篇几百块的文档很正常（本机实测最长 42 块），
// 而翻页一旦撞到上限，返回的列表就是**缺一截**的——面板显示「共 42 块」却只列 32 块，
// 或者反过来按列出来的条数报了个假数。所以撞上限时报错，不交出一份不完整的清单。
const (
	scrollPage     = 128
	scrollMaxPages = 64
)

// ListByDoc 取回一篇的全部块（按 chunk_idx 升序），走 /points/scroll 翻页直到 next_page_offset 为 null。
//
// 三条从本机 1.19.2 逐字量过、凭印象一定会写错的形状（探针账面见 scratch/kbmgmut/probe_last.json）：
//  1. **返回顺序是点 id（UUID）序，不是块序**——实测同一篇取回的是 [3,6,11,43,1,2,26,...]。
//     所以这一头必须自己按 chunk_idx 排；不排的话面板的「第 1 块 / 第 2 块」是乱的，
//     而向量侧一切正常，只有人在界面上看得见（这一族最恨的形态）。
//  2. 末页的 next_page_offset 是 **null**（不是缺字段、也不是空串）——判「翻完了」只认这一个形状。
//     把它当「还有下一页」会一直翻到撞上限并报错；当「缺字段」则在这份服务端上等价于 null，侥幸没事。
//  3. 点 id 在我们自己的集合里恒为 UUID 字符串，但 Qdrant 也允许无符号整数 id（别的写手建的同名集合）。
//     所以按 RawMessage 收：解码成数字时原样转字符串，而不是让整次读回挂在 json 类型错上。
//
// 空 docID 就地拒（与 DeleteByDoc 同一条款）：只按 kb_id 过滤的 scroll 会把整库扫进内存，
// 而调用方（面板那格）传空的原因通常是接线掉了，不是真想看整库。
func (s *Store) ListByDoc(ctx context.Context, kbID, docID string) ([]kb.Point, error) {
	if strings.TrimSpace(docID) == "" {
		return nil, fmt.Errorf("逐块读取必须有 doc_id（空 doc_id 会把集合 %s 整库扫出来）",
			strings.TrimSpace(s.cfg.Collection))
	}
	path, err := s.collectionPath(queryPath("/points/scroll", nil))
	if err != nil {
		return nil, err
	}
	filter := mustFilter(kbID, docID)
	out := make([]kb.Point, 0, scrollPage)
	var offset any
	for page := 0; ; page++ {
		if page >= scrollMaxPages {
			return nil, fmt.Errorf("集合 %s 里这篇（doc_id=%s）超过 %d 块（每页 %d × %d 页），拒绝返回一份缺块的清单；"+
				"请把切块上限 ai.kb.chunkChars 调大或拆分该文档",
				s.cfg.Collection, docID, scrollPage*scrollMaxPages, scrollPage, scrollMaxPages)
		}
		body := map[string]any{"filter": filter, "limit": scrollPage, "with_payload": true}
		if offset != nil {
			body["offset"] = offset
		}
		var resp struct {
			Result struct {
				Points []struct {
					ID      json.RawMessage `json:"id"`
					Payload kb.Payload      `json:"payload"`
				} `json:"points"`
				NextPageOffset json.RawMessage `json:"next_page_offset"`
			} `json:"result"`
		}
		if err := s.r.post(ctx, path, body, &resp); err != nil {
			return nil, err
		}
		for _, p := range resp.Result.Points {
			out = append(out, kb.Point{ID: rawIDToString(p.ID), Payload: p.Payload})
		}
		// null / 缺字段都算翻完（本机只回 null，缺字段是这份客户端解析不出该键时的同一形状）。
		if len(resp.Result.NextPageOffset) == 0 || string(resp.Result.NextPageOffset) == "null" {
			break
		}
		var next string
		if err := json.Unmarshal(resp.Result.NextPageOffset, &next); err != nil {
			return nil, fmt.Errorf("解析 scroll 的 next_page_offset 失败（期望字符串或 null，实得 %s）: %w",
				string(resp.Result.NextPageOffset), err)
		}
		offset = next
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Payload.ChunkIdx < out[j].Payload.ChunkIdx })
	return out, nil
}

// rawIDToString 把点 id 那一格收成字符串：UUID 是字符串，别的写手建的集合可能是无符号整数。
func rawIDToString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(strings.TrimSpace(string(raw)), `"`)
}

// countBy 按一份 must 过滤数点数。Count 与 DeleteByDoc 共用这一份请求形状——
// 两处各写一遍就会出现「一边带 doc_id、一边不带」的过滤分叉，而计数的用途恰恰是核对删除范围。
func (s *Store) countBy(ctx context.Context, filter map[string]any) (int, error) {
	path, err := s.collectionPath("/points/count")
	if err != nil {
		return 0, err
	}
	var resp struct {
		Result struct {
			Count int `json:"count"`
		} `json:"result"`
	}
	if err := s.r.post(ctx, path, map[string]any{"exact": false, "filter": filter}, &resp); err != nil {
		return 0, err
	}
	return resp.Result.Count, nil
}

// Close 释放连接。标准库 http.Client 没有显式关闭语义，留着接口位置（幂等）。
func (s *Store) Close() error { return nil }

// wirePoint Qdrant 的请求体形状。业务字段整组挂在 "payload" 键下——那是 upsert 端的格式，
// 摊平到点的顶层会被服务端当成未知字段忽略掉，过滤与取回原文一起失效且不报错。
type wirePoint struct {
	ID      string     `json:"id"`
	Vector  []float32  `json:"vector"`
	Payload kb.Payload `json:"payload"`
}

func toWire(points []kb.Point) []wirePoint {
	out := make([]wirePoint, 0, len(points))
	for _, p := range points {
		out = append(out, wirePoint{ID: p.ID, Vector: p.Vector, Payload: p.Payload})
	}
	return out
}

// mustFilter 组装 must 过滤条件；docID 为空表示不限定到单篇。
func mustFilter(kbID, docID string) map[string]any {
	must := []map[string]any{matchKey("kb_id", kbID)}
	if strings.TrimSpace(docID) != "" {
		must = append(must, matchKey("doc_id", docID))
	}
	return map[string]any{"must": must}
}

func matchKey(key, value string) map[string]any {
	return map[string]any{"key": key, "match": map[string]any{"value": value}}
}
