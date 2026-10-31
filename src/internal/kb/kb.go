// Package kb 是知识库域的核心层：接口、值对象、工厂注册表、降级实现。
//
// 形状与 src/internal/engine 一致（接口 + 实现类 + 独立子包 + 工厂类）：
//   - 本文件及同包其余非实现文件为「核心层」：纯 Go，任何环境都编译，不含 ONNX 与 HTTP 依赖。
//   - kb/gemma 是 Embedder 的本地推理实现类（//go:build cgo，EmbeddingGemma 2 + Go 侧 BPE 分词）。
//   - kb/qdrant 是 VectorStore 的实现类（纯 Go，标准库 HTTP，不引第三方 SDK）。
//   - 工厂（factory.go）按注册表挑第一个 Available() 的实现类，挑不到就落到本包的降级实现。
//
// 为什么向量在 Qdrant、文档台账在 SQLite：增量入库要按「文件内容哈希」判断哪些篇要重灌，
// 这是一张按 kb_id 过滤的关系表该干的事；而块正文与向量只在 Qdrant 存一份，
// SQLite 再抄一份就成了两处货币（改一边忘一边的经典事故源）。
package kb

import (
	"context"
	"errors"
	"fmt"
)

// Embedder 把文本编码成定长语义向量的抽象。
//
// 查询与段落两个通道分开是必须的：EmbeddingGemma 2 是 task-steered 模型，
// 两侧各加不同的指令前缀（见 gemma 包的两个常量），同一个句子走错通道会静默掉检索质量——
// 编译照过、单条向量的数值交叉验证也照绿，只有真实检索指标抓得住（见 docs 里的 A3）。
type Embedder interface {
	// Name 引擎标识，进日志与节点输出。
	Name() string
	// Available 报告当前环境能否真跑。false 时必须给出人话原因：
	// 节点侧那句「知识库不可用」的文案直接取自这里，原因说不清用户就无从自救。
	Available() (bool, string)
	// Dim 向量维度（EmbeddingGemma 2 = 768）。向量库建集合用它，不许另配一份。
	Dim() int
	// MaxTokens 单条文本送入模型前的 token 上限，超出截断。
	MaxTokens() int
	// EmbedQueries 批量编码「查询」侧文本。
	EmbedQueries(texts []string) ([][]float32, error)
	// EmbedPassages 批量编码「段落/文档」侧文本（入库走这里）。
	EmbedPassages(texts []string) ([][]float32, error)
}

// Payload 一个向量块在向量库里的业务字段。
//
// 没有「这块有多少 token」这一列：截断发生在嵌入器内部，把估出来的字数当 token 数落库
// 就是一个看起来能量、其实没人校准过的假读数（该仓库对假旋钮的口径：填了/显示了就必须真生效）。
type Payload struct {
	KBID       string `json:"kb_id"`
	DocID      string `json:"doc_id"`
	SourcePath string `json:"source_path"`
	SourceName string `json:"source_name"`
	ChunkIdx   int    `json:"chunk_idx"`
	Text       string `json:"text"`
	UpdatedAt  int64  `json:"updated_at"`
	// Media 非文本块的模态标记：image / audio / video，带时间范围时形如 "video@30-60"（秒）。
	//
	// 空串＝普通文本块。为什么单开一列而不是塞进 Tags：Tags 是**用户可编辑**的（面板上能改、
	// 改了不触发重嵌），把机器写的事实放进去，用户一次编辑就会把它覆盖掉；
	// 而它是检索侧把命中说清楚的落点（「这段视频的第 30–60 秒像」），丢了就只剩一条空白文本。
	Media string `json:"media,omitempty"`
	// Tags 一块的人为标签（面板「文档块」那一格的 tag chips 与编辑抽屉的「标签」那一格）。
	// 只随 payload 存一份在向量库里，改标签**不触发重嵌**（向量只由 Text 决定，见 manage.go 编辑那一路）：
	// 于是「只改了标签」不会白等一次嵌入，也不会让同一块的向量随每次贴标签而漂移。
	// 扫描入库的正常文档这一列恒为 nil（没有人为标签）；序列化为 JSON 时 nil 会写成 null，
	// 检索/取回时缺键解回 nil，面板按空数组处理，不留「undefined」的假读数。
	Tags []string `json:"tags"`
}

// Point 待写入向量库的一条记录。
type Point struct {
	// ID 必须是 UUID 或无符号整数（Qdrant 的硬约束）。由 PointID() 从
	// (kbID, docID, chunkIdx) 确定性推出，于是同一篇文档重灌落进同一批 id = 天然幂等。
	ID      string
	Vector  []float32
	Payload Payload
}

// Hit 一次召回结果。
type Hit struct {
	Score   float64
	Payload Payload
}

// VectorStore 向量库抽象。
type VectorStore interface {
	// Name 实现标识，进日志与节点输出。
	Name() string
	// Available 报告能否真用。false 必须带人话原因（与 Embedder 同口径）。
	// 只在构造时探一次，不在每次调用上重复发网络请求。
	Available() (bool, string)
	// EnsureCollection 幂等建集合；dim 与已存在集合不一致时必须报错返回，
	// 绝不静默截断或自动重建（后者等于删数据）。
	EnsureCollection(ctx context.Context, dim int) error
	// Upsert 批量写入。
	Upsert(ctx context.Context, points []Point) error
	// DeleteByDoc 删掉某篇文档的全部块，返回删除条数；docID 为空时实现类必须拒绝（那是整库删除的形状）。
	DeleteByDoc(ctx context.Context, kbID, docID string) (int, error)
	// DeletePoints 按点 id 精确删掉若干块（面板逐块删除与「删除所选」批量删除走这一条），返回传入的 id 数。
	// 与 DeleteByDoc 的区别承重：DeleteByDoc 按 (kb_id, doc_id) 整篇删，会带走这一篇的全部块；
	// 块级写侧只动用户选中的那几块，必须保留同一篇其余块的确定性 id（见 PointID）——
	// 所以这里按 id 精确删，删单块不会重嵌、也不会把邻居块的 id 挪位。
	// kbID 为空或 ids 为空必须拒绝：前者是「不加库过滤」的形状，后者是「一次空删除」却报成功。
	// 点 id 由 PointID(kbID, docID, idx) 从库加盐推出、全局唯一，因此即便传入他库的 id 也只会在本库集合里查无此点、
	// 静默不删（Qdrant 的 delete-by-ids 幂等），不存在跨库误删——但调用方仍须经归属闸（ownBase）确认 kbID 属于本人。
	DeletePoints(ctx context.Context, kbID string, ids []string) (int, error)
	// SetPointPayload 只替换某一点的 payload 业务字段、**不动向量**（面板「只改标签」那一档走这里，不重嵌）。
	// 这是块级写侧唯一一条「改了点东西但不重算向量」的路：正文没变、只换了标签，重嵌就是白等一次 ONNX，
	// 且会让同一块的向量随每次贴标签漂移。所以这一条必须存在，界面上那句「只改标签不会重新生成向量」才是实话。
	// payload 整组替换（与 Upsert 落的那一份同形，键即 Payload 的 json tag）；pointID 与 kbID 任一为空必须拒绝。
	SetPointPayload(ctx context.Context, kbID, pointID string, payload Payload) error
	// Search 按 kb_id 过滤的向量召回；minScore 以下的丢弃。
	Search(ctx context.Context, kbID string, vector []float32, topK int, minScore float64) ([]Hit, error)
	// ListByDoc 取回某篇文档的全部块（**按 chunk_idx 升序**），不取向量，供管理面板逐块核对。
	// docID 为空必须拒绝——那是「把整库扫出来」的形状，与 DeleteByDoc 同一条款。
	// 返回的 Point.Vector 恒为 nil：这一条只读正文与元字段，把 768 维向量搬回来没有任何读者。
	ListByDoc(ctx context.Context, kbID, docID string) ([]Point, error)
	// Count 某库当前块数。
	Count(ctx context.Context, kbID string) (int, error)
	// Close 释放底层连接。
	Close() error
}

// ErrNotAvailable 实现类不可用时的统一错误类型，Message 是给人看的那句话。
//
// 单独一个类型而不是 fmt.Errorf：知识库整条链路最常见的失败形态就是「环境没就位」，
// 调用方需要把它与「真的算错了」区分开——前者要在节点输出里解释怎么装，后者才是 bug。
type ErrNotAvailable struct{ Message string }

func (e *ErrNotAvailable) Error() string { return e.Message }

// Unavailable 构造「环境未就位」错误。
func Unavailable(format string, args ...any) error {
	return &ErrNotAvailable{Message: fmt.Sprintf(format, args...)}
}

// IsUnavailable 判断 err 是否为环境未就位。
//
// 用 errors.As 而不是类型断言：链路中间任何一处 fmt.Errorf("%w") 包装都会让裸断言失效，
// 而「环境未就位」被误判成「真的算错了」的症状是节点直接报 error 收尾、整轮画布判死。
func IsUnavailable(err error) bool {
	var target *ErrNotAvailable
	return errors.As(err, &target)
}

// ErrRefusal 是「用户点了，但这一步我们主动不动手」那一类错误。
//
// 它与环境未就位、与服务端 5xx 是三件事：那一格 HTTP 状态码要回 400 并原话说清为什么，
// 而不是 500 一句堆栈。以前这几条判据住在 handler 里按**错误原文的子串**认
// （`strings.Contains(err.Error(), "不能删除")`）：实现类把那句话改个标点，400 就静默变 500，
// 而单测里塞的假错误照抄同一个子串，一路绿到真线上才把堆栈甩给用户。类型化之后
// 「这是不是一次拒绝」由构造它的那一处说了算，不再靠文案。
type ErrRefusal struct{ Message string }

func (e *ErrRefusal) Error() string { return e.Message }

// Refusal 构造一次主动拒绝。Message 必须是能直接给用户看的那句人话。
func Refusal(format string, args ...any) error {
	return &ErrRefusal{Message: fmt.Sprintf(format, args...)}
}

// IsRefusal 判断 err 是否为主动拒绝（同样走 errors.As：中间任何一层 %w 包装都不许让它失效）。
func IsRefusal(err error) bool {
	var target *ErrRefusal
	return errors.As(err, &target)
}
