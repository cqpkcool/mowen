package qdrant

// 集合管理这一族（详情读数 / 建 / 清空 / 删 / 点页浏览 / 连通性探测）从 local.go 搬出来的一份。
//
// 为什么单独一份：搬之前 local.go 是 1,058 行，撞的是仓库那道 1,000 行体量围栏
//（TestNoOversizedSourceFiles）。按「进程生命周期」与「集合管理」切是这套代码里最不动行为的一刀
// ——前者的读者是 Start/Stop/端口/进程表，后者的读者全是 REST 请求，两组函数除了都挂在同一个
// *Local 上之外没有别的牵连。因此既不需要往 allowlist 里加条目，也不需要改任何一行逻辑。
//
// 留下的接缝（都在 local.go 与 rest.go 里，这一份只引用、不复制）：
//   - l.r 那套 REST 收发与它手上的 badURL 闸
//   - l.cfg 里那三格：地址、API key、在用集合名
//   - kb.CheckCollectionName 那道名字闸（全仓唯一出处）

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// CollectionDetail 一个集合的完整读数（库信息格「详情」那一面板）。
//
// 维度那一路径是 result.config.params.vectors.size —— store.go 里已经为它栽过一次
// （少写一层 config 时 json 解析不报错、维度安静地留零值，于是任何已存在的集合都被判成 0 维）。
// 同一个形状第二次读，就把那条实测结论一起带过来，别照着 Qdrant 别的版本文档改。
//
// vectors 与 optimizer_status 两格单独拿 RawMessage 再解：这两处是服务端跨版本最容易换形状的地方
// （命名向量把 vectors 变成一个对象、optimizer_status 从字符串变成对象）。把它们和 points_count
// 塞进同一个结构体时，一次形状分叉会让**整包**解析失败，界面上就是「详情读不出来」，
// 而点数/段数那几格本来完全解得出来。分开解 = 坏一格只瞎一格。
func (l *Local) CollectionDetail(ctx context.Context, name string) (kb.CollectionDetail, error) {
	var d kb.CollectionDetail
	name = strings.TrimSpace(name)
	if err := kb.CheckCollectionName(name); err != nil {
		return d, err
	}
	if l.r.badURL != "" {
		return d, fmt.Errorf("%s", l.r.badURL)
	}
	code, body, err := l.r.do(ctx, http.MethodGet, "/collections/"+url.PathEscape(name), nil, 1)
	if err != nil {
		if isConnErr(err) {
			return d, fmt.Errorf("连不上向量库（%s）：先把 Qdrant 启动起来（知识库管理面板的「库信息」页有一枚启动钮）", l.cfg.QdrantBaseURL)
		}
		return d, err
	}
	if code == http.StatusNotFound {
		return d, fmt.Errorf("集合 %q 不存在——可能刚被删掉，回上一页点「刷新」再看", name)
	}
	if code != http.StatusOK {
		return d, statusErr(http.MethodGet, "/collections/{name}", code, body)
	}
	var resp struct {
		Result struct {
			Status          string          `json:"status"`
			OptimizerStatus json.RawMessage `json:"optimizer_status"`
			PointsCount     int             `json:"points_count"`
			IndexedVectors  int             `json:"indexed_vectors_count"`
			SegmentsCount   int             `json:"segments_count"`
			PayloadSchema   map[string]struct {
				DataType string `json:"data_type"`
				Points   int    `json:"points"`
			} `json:"payload_schema"`
			Config struct {
				Params struct {
					Vectors       json.RawMessage `json:"vectors"`
					OnDiskPayload bool            `json:"on_disk_payload"`
				} `json:"params"`
			} `json:"config"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return d, fmt.Errorf("向量库应答不是认得的形状（/collections/{name}）：%v", err)
	}
	r := resp.Result
	d = kb.CollectionDetail{
		Name:            name,
		Status:          r.Status,
		PointsCount:     r.PointsCount,
		IndexedVectors:  r.IndexedVectors,
		SegmentsCount:   r.SegmentsCount,
		OptimizerStatus: jsonScalar(r.OptimizerStatus),
		OnDiskPayload:   r.Config.Params.OnDiskPayload,
	}
	// 命名向量那种形状（vectors 是一个对象而不是 {size,distance}）在这里解不出维度：
	// 留 0 让界面画「—」，不许把它报成「这个库是 0 维」。
	var vec struct {
		Size     int    `json:"size"`
		Distance string `json:"distance"`
	}
	if err := json.Unmarshal(r.Config.Params.Vectors, &vec); err == nil {
		d.VectorSize, d.Distance = vec.Size, vec.Distance
	}
	active := strings.TrimSpace(l.cfg.Collection)
	d.Active = name == active && active != ""
	for key, f := range r.PayloadSchema {
		d.PayloadFields = append(d.PayloadFields, kb.PayloadField{Key: key, DataType: f.DataType, Points: f.Points})
	}
	sort.Slice(d.PayloadFields, func(i, j int) bool { return d.PayloadFields[i].Key < d.PayloadFields[j].Key })
	return d, nil
}

// jsonScalar 把「可能是字符串、也可能是对象」的一格回包收成一句人话。
// 对象取它第一个键（optimizer_status 的 {"ok":true} 与 {"error":"..."} 都是这个形状）。
func jsonScalar(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var v string
		if json.Unmarshal(raw, &v) == nil {
			return v
		}
		return ""
	}
	if s[0] == '{' {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil && len(m) > 0 {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return keys[0]
		}
	}
	return ""
}

// Probe 只读探一次「这个地址到底是不是一个在应答的向量库」。
//
// 三条纪律，都是这一条能开出去的前提：
//   - **不带 API key**。这一发要去的是用户现敲的地址，把 ai.kb.qdrantApiKey 跟着递过去，
//     等于让面板变成一个把本机凭据往外发的出口。newRest 第二个实参给的是空串，不是 l.cfg 那一格。
//   - **路径固定**。地址是用户给的，路径不是：只打 /readyz 与根信息那两发，探完就收，
//     不拿它当通用 HTTP 代理（那才是这一条真正要防的东西）。
//   - **一个字都不写**。它不改 ai.kb.qdrantBaseUrl、不建 Store 实例、不动进程。
//     要换生效地址请回节点配置那一格改，那里是唯一可写出处；这一条只回答「填进去会不会通」。
func (l *Local) Probe(ctx context.Context, baseURL string) kb.ProbeReading {
	out := kb.ProbeReading{BaseURL: strings.TrimSpace(baseURL)}
	r, err := newRest(out.BaseURL, "")
	if err != nil {
		out.Reason = err.Error()
		return out
	}
	ok, why := r.check(ctx)
	out.Reachable = ok
	if !ok {
		out.Reason = why
		return out
	}
	// 版本读不出来不影响 reachable——那一句已经在 Status 里说过一次道理：端口上是个别的东西时，
	// 「应答的是个什么东西」比一个空的版本号有用，所以这里宁可不填版本也不改写 reachable。
	var root struct {
		Version string `json:"version"`
	}
	if e := r.getOnce(ctx, "/", &root); e == nil {
		out.Version = root.Version
	}
	return out
}

// DeleteCollection 删一个集合并返回动作之后的读数。
//
// 两道闸都住在这：① 名字非法（空 / 含 / ? # & 空格制表）直接拒——名字来自界面，但
// DELETE /collections/{name} 是拼出来的，含这些字符会把这一发打到别处去（闸本身收在
// kb.CheckCollectionName，这一族五个动词共用一处判据）。
// ② **正在被知识库用的那一个不许删**（name == ai.kb.collection）：那会直接打掉在线检索的向量库，
// 用户想清「未使用」却把在用的也删了，比误删更糟。这是后端硬闸，前端即便漏画那枚钮也不会放过去。
// 404 当作已删除：清理场景里「已经不在了」是目标态，不是错误。
func (l *Local) DeleteCollection(ctx context.Context, name string) (kb.LocalReading, error) {
	name = strings.TrimSpace(name)
	// 名字那道闸全仓只有 kb.CheckCollectionName 一处：这一族后来有五个动词都要过它，
	// 各写一份 ContainsAny 就会出现「列表里点得开、删却删不掉」那种只对一半的闸。
	if err := kb.CheckCollectionName(name); err != nil {
		st, _ := l.Status(ctx)
		return st, err
	}
	active := strings.TrimSpace(l.cfg.Collection)
	if name == active && active != "" {
		st, _ := l.Status(ctx)
		return st, kb.Refusal("集合 %q 是知识库当前在用的，不能删除（它仍被本节点检索）", name)
	}
	code, _, err := l.r.delete(ctx, "/collections/"+name)
	if err != nil {
		// 404 = 已经不在：清理场景把「已删」当成功，不报错。
		if code == http.StatusNotFound {
			st, _ := l.Status(ctx)
			return st, nil
		}
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("删除集合 %q 失败：%v", name, err)
	}
	st, _ := l.Status(ctx)
	return st, nil
}

// scrollBatch / maxScrollScan 一次 scroll 翻页的批量与整个读取过程的扫描上限。
// 上限是给「q 过滤」那一路的兜底：匹配稀疏时不能为凑满 limit 把一个百万点的库
// 翻进一次 HTTP 请求里——扫到顶就带着已凑到的（可能不足 limit）如实返回。
const (
	scrollBatch   = 128
	maxScrollScan = 2048
	// sampleTextMax 单条样例正文的截断长度：样例是「看一眼库里灌了什么」，不是全文阅读器。
	sampleTextMax = 400
)

// ScrollPoints 取一个集合里的一**页**向量点样例（库信息格「点集合名」那一入口的读口）。
//
// 走 Qdrant 的 /points/scroll（带 payload、不带向量）：样例只要人看得懂的那几格。
// q 非空时按块正文/篇名/文档 id 的子串过滤（大小写不敏感）——Qdrant 的 scroll 只认结构化
// filter，文本子串这种「人话过滤」只能在这一侧边翻边挑，上限兜底见 maxScrollScan。
// 每页一次、不带重试（attempts=1）：与 Status 那族同一口径，管理面要的是立刻如实，
// 扛启动竞态的重试是写路径（入库/召回）的事。
//
// 游标 NextOffset 取的是**这一趟最后看过的那一枚点的 id**，不是服务端回的 next_page_offset。
// 两个理由，第二个更要紧：
//   - 凑满 limit 时我们往往停在某一批的中途（一批 128 条只用到第 9 条），next_page_offset 指的是
//     「这一批之后」，拿它续翻会把这一批剩下的 119 条整个跳过——用户看见的就是「下一页凭空少一截」；
//   - 过滤词很稀时这一趟可能一条都没匹配上，此时若游标只认「匹配到的最后一条」，翻页就会
//     原地不动、永远重扫同一窗口。所以它记的是**看过**的最后一条，哪怕没匹配上。
//
// 翻到库尾（服务端没有 next_page_offset 且这一批已看完）时游标回空串，界面据此收起「下一页」。
func (l *Local) ScrollPoints(ctx context.Context, collection, q string, limit int, offset string) (kb.PointPage, error) {
	var page kb.PointPage
	if l.r.badURL != "" {
		return page, fmt.Errorf("%s", l.r.badURL)
	}
	name := strings.TrimSpace(collection)
	if err := kb.CheckCollectionName(name); err != nil {
		return page, err
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}
	needle := strings.ToLower(strings.TrimSpace(q))

	var cursor any = parseScrollOffset(offset)
	scanned := 0
	done := false
	for len(page.Samples) < limit && scanned < maxScrollScan {
		req := map[string]any{"limit": scrollBatch, "with_payload": true}
		if cursor != nil {
			req["offset"] = cursor
		}
		raw, err := json.Marshal(req)
		if err != nil {
			return page, fmt.Errorf("向量库请求体编码失败: %w", err)
		}
		code, body, err := l.r.do(ctx, http.MethodPost,
			"/collections/"+url.PathEscape(name)+"/points/scroll", raw, 1)
		if err != nil {
			if isConnErr(err) {
				return page, fmt.Errorf("连不上向量库（%s）：先把 Qdrant 启动起来（知识库管理面板的「库信息」页有一枚启动钮）", l.cfg.QdrantBaseURL)
			}
			return page, err
		}
		if code == http.StatusNotFound {
			return page, fmt.Errorf("集合 %q 不存在——可能刚被删掉，回上一页点「刷新」再看", name)
		}
		if code != http.StatusOK {
			return page, statusErr(http.MethodPost, "/points/scroll", code, body)
		}
		var batch struct {
			Result struct {
				Points []struct {
					ID any `json:"id"`
					// 原样一份 + 认得的一份：界面那一格「完整 payload」要的是前者，
					// 卡片头那几格与过滤匹配要的是后者。只留后者，别的程序建的集合
					// （字段我们不认）就会画出一片空，看着像「这库里什么都没有」。
					Payload json.RawMessage `json:"payload"`
				} `json:"points"`
				Next json.RawMessage `json:"next_page_offset"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &batch); err != nil {
			return page, fmt.Errorf("向量库应答不是认得的形状（/points/scroll）：%v", err)
		}
		if len(batch.Result.Points) == 0 {
			done = true
			break
		}
		for _, p := range batch.Result.Points {
			id := fmt.Sprintf("%v", p.ID)
			scanned++
			cursor = id
			var pl kb.Payload
			_ = json.Unmarshal(p.Payload, &pl) // 解不出＝这不属于知识库的 schema，原样那格照样递出去
			if matchSample(pl, needle) {
				page.Samples = append(page.Samples, kb.PointSample{
					ID:          id,
					SourceName:  pl.SourceName,
					ChunkIdx:    pl.ChunkIdx,
					Text:        truncateSample(pl.Text),
					Media:       pl.Media,
					PayloadJSON: payloadJSONOf(p.Payload),
				})
				if len(page.Samples) >= limit {
					break
				}
			}
		}
		// 服务端没给游标＝这一批就是库尾；即便我们是在批中途凑满的，后面也没有更多点了。
		if len(batch.Result.Next) == 0 || string(batch.Result.Next) == "null" {
			done = true
			break
		}
	}
	page.Scanned = scanned
	// 撞上扫描上限而收队时如实说一声：此时「本页 N 条」不代表「库里只剩这些」。
	page.Truncated = !done && len(page.Samples) < limit
	if !done && cursor != nil {
		page.NextOffset = fmt.Sprintf("%v", cursor)
	}
	return page, nil
}

// parseScrollOffset 把界面递回的游标还原成 Qdrant 认的那一种：无符号整数还是字符串。
// 点 id 在本知识库一侧永远是 UUID 字符串（kb.PointID 推出来的），但管理面看得见的集合
// 完全可能是别的程序用数字 id 建的——那一头的游标必须是 JSON 数字，带引号会被服务端判非法。
func parseScrollOffset(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if n, err := strconv.ParseUint(s, 10, 64); err == nil {
		return n
	}
	return s
}

// payloadJSONOf 把这一条的原样 payload 排成**多行缩进**的 JSON 文本给界面回显。
// 为什么不是 json.Marshal(json.Unmarshal(...))：重新序列化会改写数字的字面（大整数、高精度浮点、
// 1e300 那一族都会被打回「最短可表示」），而这一格存在的理由恰恰是「如实」——它要能替一个字段形状
// 我们根本不认的外来集合说真话。json.Indent 只在 token 之间插空白，token 本身一字不搬。
// 为什么不在界面侧 JSON.parse 后再 stringify：那一趟同样过 float64，且把「原样」的承诺搬到了浏览器里，
// 而载荷里最宽的恰恰是那条 Windows 长路径 —— 换行是排版，谁排都得说同一句话，就该只有一个出处。
// 解不出（不是合法 JSON）时回原文：宁可界面画一段奇怪的文本，也不要在传输路上把那一格抹成空。
func payloadJSONOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		return string(raw)
	}
	return pretty.String()
}

// CreateCollection 建一个空的向量集合。
//
// 度量固定 Cosine：知识库的 minScore 口径来自 Cosine（store.go EnsureCollection 里那句
// 「距离度量是 %s，而知识库按 Cosine 打分」就是它），这里开一个下拉让用户选度量，等于允许他
// 建出一个本节点用不了、面板却说不出为什么用不了的库。要建别的度量请走命令行，别从这面面板进。
//
// 与在用的那个集合同名时直接拒（不是「409 也算成功」）：store.go 那条建库路径按 409 放过，
// 是因为它同时校验过维度一致；这一头是用户手填的名字，撞名恰恰是最需要拦下来的形状——
// 撞上了什么也没改，界面却会画出一句「建好了」。
func (l *Local) CreateCollection(ctx context.Context, name string, dim int) (kb.LocalReading, error) {
	name = strings.TrimSpace(name)
	if err := kb.CheckCollectionName(name); err != nil {
		st, _ := l.Status(ctx)
		return st, err
	}
	if dim <= 0 {
		st, _ := l.Status(ctx)
		return st, kb.Refusal("向量维度必须是正整数（收到 %d）——这一格填的是嵌入模型输出的数组长度", dim)
	}
	if active := strings.TrimSpace(l.cfg.Collection); name == active && active != "" {
		st, _ := l.Status(ctx)
		return st, kb.Refusal("集合 %q 已经存在，且正是知识库当前在用的那一个——这里只建新的，不改已有的", name)
	}
	code, body, err := l.r.put(ctx, "/collections/"+url.PathEscape(name), map[string]any{
		"vectors": map[string]any{"size": dim, "distance": "Cosine"},
	}, nil)
	if err != nil {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("建集合 %q 失败：%v", name, err)
	}
	if code != http.StatusOK && code != http.StatusCreated {
		st, _ := l.Status(ctx)
		if code == http.StatusConflict {
			return st, kb.Refusal("集合 %q 已经存在（不需要再建一次）", name)
		}
		return st, statusErr(http.MethodPut, "/collections/{name}", code, body)
	}
	st, _ := l.Status(ctx)
	return st, nil
}

// ClearCollection 清空一个集合的全部向量点、**保留集合本身**。
//
// 形状是「记下维度与度量 → 删集合 → 按原形状重建」，不是按过滤删全库：本机 1.19.2 上
// delete-by-filter 需要一个能匹配所有点的 filter，而「空 filter」在这一族里历来是
// 被拒绝的形状（store.go DeleteByDoc 那句「空 doc_id 会把整库删掉」就是它）。
// 重建那一步带原维度，所以清完之后节点照样能往里灌，字段索引则确实没了——那句话
// 界面必须说（ensureKbIndex 会在下一次入库时补回来，不是永久缺失）。
//
// 在用的那一个**允许**清空：这正是「重灌前清库」的入口。不可逆，所以 handler 那一头
// 要用户把集合名逐字打一遍才放行（见 handler 的 confirm 闸）。
func (l *Local) ClearCollection(ctx context.Context, name string) (kb.LocalReading, error) {
	name = strings.TrimSpace(name)
	if err := kb.CheckCollectionName(name); err != nil {
		st, _ := l.Status(ctx)
		return st, err
	}
	detail, err := l.CollectionDetail(ctx, name)
	if err != nil {
		st, _ := l.Status(ctx)
		return st, err
	}
	dim, distance := detail.RebuildShape()
	if dim <= 0 {
		st, _ := l.Status(ctx)
		return st, kb.Refusal("读不出集合 %q 的向量维度，无法按原形状重建——不敢把它删掉再建一个 0 维的", name)
	}
	if code, _, err := l.r.delete(ctx, "/collections/"+url.PathEscape(name)); err != nil || (code != http.StatusOK && code != http.StatusNotFound) {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("清空集合 %q 失败：第一步删集合没有成功（%v，状态码 %d）——集合与其中的点都还在", name, err, code)
	}
	if code, body, err := l.r.put(ctx, "/collections/"+url.PathEscape(name), map[string]any{
		"vectors": map[string]any{"size": dim, "distance": distance},
	}, nil); err != nil || (code != http.StatusOK && code != http.StatusCreated) {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("集合 %q 已经删空、但按原形状（%d 维 / %s）重建失败：%v %s"+
			"——现在这个集合是空的，且它的字段索引没了；下一次入库会把它重建回来", name, dim, distance, err, string(body))
	}
	st, _ := l.Status(ctx)
	return st, nil
}

// DeletePoints 按点 id 精确删掉一个集合里的若干条，返回点名的条数。
//
// wire 那一格叫 points 不叫 ids：本机 1.19.2 上拿 ids 发过去直接 400、计数纹丝不动
// （这条实测结论在 store.go DeletePoints 里已经付过一次学费，两个动词共用同一种写法）。
// 空 ids 拒绝：那是「什么都没删」却报成功的假绿形状。
func (l *Local) DeletePoints(ctx context.Context, collection string, ids []string) (int, error) {
	name := strings.TrimSpace(collection)
	if err := kb.CheckCollectionName(name); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, kb.Refusal("删除向量点至少要点名一枚 id（空清单不该报成「删了 0 条的成功」）")
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return 0, kb.Refusal("删除向量点收到一枚空的点 id：多半是前端把未选中的行也发了过来")
		}
	}
	path := queryPath("/collections/"+url.PathEscape(name)+"/points/delete", map[string]string{"wait": "true"})
	if err := l.r.post(ctx, path, map[string]any{"points": ids}, nil); err != nil {
		return 0, fmt.Errorf("删除向量点失败：%v", err)
	}
	return len(ids), nil
}

// matchSample 一条点要不要进样例清单：q 为空全要；非空时对块正文/篇名/文档 id 做
// 大小写不敏感的子串匹配（Media 标记也一并放开，搜「video」能搜到视频段）。
func matchSample(p kb.Payload, needle string) bool {
	if needle == "" {
		return true
	}
	hay := strings.ToLower(p.Text + "\n" + p.SourceName + "\n" + p.DocID + "\n" + p.Media)
	return strings.Contains(hay, needle)
}

// truncateSample 单条样例正文的截断，按 rune 数不按字节——中文断在半个字上比截断本身更难看。
func truncateSample(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= sampleTextMax {
		return string(r)
	}
	return string(r[:sampleTextMax]) + "…"
}
