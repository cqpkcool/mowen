package kb

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// 知识域台账（SQLite）：库与文档两行表，记「哪个目录、有哪几篇、内容哈希是多少」。
//
// 向量与块正文一律不在这里（它们在 VectorStore 里只存一份）。这里只回答增量入库的那个问题：
// 「这个文件的内容哈希和上次一样吗」——那是按 kb_id 过滤的关系查询，而向量库做不了它。
// 反之把块正文也抄进 SQLite 就是两处货币：改一边忘一边，且没有第三个出处来裁决谁对。

const (
	// BaseStatusEmpty 建了库但还没灌过（一次入库都没成功）。
	BaseStatusEmpty = "empty"
	// BaseStatusReady 最近一次入库成功，可被检索。
	BaseStatusReady = "ready"
	// BaseStatusError 最近一次入库整体失败，检索会拿到空结果——必须看得见。
	BaseStatusError = "error"

	// DocStatusOK 已切块并写入向量库。
	DocStatusOK = "ok"
	// DocStatusSkipped 按规则跳过（超大小上限 / 扩展名不在白名单），不是失败。
	DocStatusSkipped = "skipped"
	// DocStatusError 解析或嵌入失败，原因在 LastError。
	DocStatusError = "error"
)

// Base 一个知识库（指向本机一个目录）。
type Base struct {
	ID         string // BaseID(workerID, name)
	WorkerID   string
	Name       string
	SourcePath string // 绝对路径，入库扫描的根
	// ServerURL 最近一次入库时向量**实际落在哪台 server 上**（kb.Service.BaseURL() 的现值）。
	// 画布节点上那格「向量库地址(kbServerUrl)」可以是空的（＝用全机默认），所以这一列存的永远是
	// 换好的生效值，不是用户填的原文——否则「留空」与「填了同一个地址」会记成两种形状，
	// 不一致判定就得再解一遍缺省链（第二个出处，见 config.effectiveBaseURL 那段）。
	// 它的唯一读者是不一致告警：检索这次指向 B、上次入库在 A，那 0 条命中必须在输出里说清是寻址，
	// 而不是让用户以为资料库里没相关内容（同一条「静默零召回」防线条款，见 knowledge.go 顶部第 2 条）。
	ServerURL  string
	Status     string
	DocCount   int
	ChunkCount int
	LastError  string
	IngestedAt int64 // 最近一次成功入库（毫秒 epoch），0 = 从未
	CreatedAt  int64
	UpdatedAt  int64
}

// Doc 库里的一篇文档。
type Doc struct {
	ID          string // DocID(kbID, absPath)
	KBID        string
	SourcePath  string
	SourceName  string
	ContentHash string
	ChunkCount  int
	Bytes       int64
	Status      string
	LastError   string
	IngestedAt  int64
	CreatedAt   int64
	UpdatedAt   int64
	// Manual 为真＝这一篇是面板「新增文档块」直接建出来的，磁盘上没有对应的源文件。
	// 它唯一的读者是整目录扫描的剪枝那一步（见 ingest.go 的 prune）：扫描把「台账里有、这一轮没扫到文件」
	// 的篇目当作已消失而删掉，而 manual 篇天生就没有文件——不豁免的话用户刚加的块下一次扫描就被静默抹掉。
	// 除此之外没有任何行为差异：检索、逐篇删除、重嵌都不看这一列（面板编辑仍按确定性 id 覆盖）。
	Manual bool
}

// Meta 知识域台账的存取面。生产走 sqliteMeta，测试走替身。
//
// 全部方法吃 context.Context：一次整目录入库可能跑几分钟（174MB 模型 + 几百篇文档），
// 没有取消句柄的话「用户点了停止」只能等它自己跑完。
type Meta interface {
	// UpsertBase 按主键写入库行（存在则更新，不改 created_at）。
	UpsertBase(ctx context.Context, b *Base) error
	// GetBase 按 id 读库，不存在返回 (nil, nil)。
	GetBase(ctx context.Context, id string) (*Base, error)
	// ListBases 列出某 worker 的全部库（按名字排序）。
	ListBases(ctx context.Context, workerID string) ([]*Base, error)
	// DeleteBase 删库行；knowledge_docs 由外键级联清掉。
	DeleteBase(ctx context.Context, id string) error
	// PutDoc 按主键写入文档行（存在则更新，不改 created_at）。
	PutDoc(ctx context.Context, d *Doc) error
	// ListDocs 列出某库的全部文档（按路径排序）。
	ListDocs(ctx context.Context, kbID string) ([]*Doc, error)
	// ListDocsPaged 列出某库某一页的文档（按路径排序），同时返回总数（含过滤条件）。
	// nameFilter 非空时按 source_name LIKE %filter% 过滤；limit <= 0 时回落到 20。
	ListDocsPaged(ctx context.Context, kbID string, offset, limit int, nameFilter string) ([]*Doc, int, error)
	// DeleteDoc 删一篇文档的台账行（向量由调用方先删）。
	DeleteDoc(ctx context.Context, id string) error
	// UpdateBaseProgress 刷新库行的计数/状态/错误与时间戳。
	//
	// 与 UpsertBase 分开是因为入库期间只有这几列在动：整行覆盖会把 name/source_path
	// 写回「开始入库那一刻」的旧值，而用户可能在这期间改了库名。
	UpdateBaseProgress(ctx context.Context, kbID, status string, docCount, chunkCount int, lastError string, ingestedAt int64) error
	// SetBaseServerURL 定点改库行的向量库地址读数。
	//
	// 单独一条而不是并进 UpsertBase：那一头是「开始入库」时写的，会把这列盖成**本轮**的地址；
	// 而本轮的向量可能一条都没往这台写（入库中途失败）。两处共用一个方法就必然出现
	// 「台账说 B、向量还在 A」的那个窗口——它正是不一致告警要抓的形态，告警自己把它盖掉了。
	// 这里只改 server_url（外加 updated_at 记这次改口），不碰 ingested_at：那列说的是「什么时候灌完」。
	SetBaseServerURL(ctx context.Context, kbID, url string) error
}

const baseCols = "id,worker_id,name,source_path,server_url,status,doc_count,chunk_count,last_error,ingested_at,created_at,updated_at"
const docCols = "id,kb_id,source_path,source_name,content_hash,chunk_count,bytes,status,last_error,ingested_at,created_at,updated_at,manual"

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBase(r rowScanner) (*Base, error) {
	b := &Base{}
	var errText sql.NullString
	err := r.Scan(&b.ID, &b.WorkerID, &b.Name, &b.SourcePath, &b.ServerURL, &b.Status,
		&b.DocCount, &b.ChunkCount, &errText, &b.IngestedAt, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	b.LastError = errText.String
	if b.Status == "" {
		b.Status = BaseStatusEmpty
	}
	return b, nil
}

func scanDoc(r rowScanner) (*Doc, error) {
	d := &Doc{}
	var errText sql.NullString
	// manual 落库是 INTEGER 0/1，按 int64 收再自己判非零：不把 *bool 直接交给 driver，
	// 是为了与全仓 bool 列同一存法（boolToInt 写、非零读）对称，也避开不同驱动对 bool 扫描的差异。
	var manualInt int64
	err := r.Scan(&d.ID, &d.KBID, &d.SourcePath, &d.SourceName, &d.ContentHash,
		&d.ChunkCount, &d.Bytes, &d.Status, &errText, &d.IngestedAt, &d.CreatedAt, &d.UpdatedAt, &manualInt)
	if err != nil {
		return nil, err
	}
	d.LastError = errText.String
	d.Manual = manualInt != 0
	return d, nil
}

// sqliteMeta Meta 的 SQLite 实现，直接持有共享连接（与 internal/loop/dao 同一套装配形状）。
type sqliteMeta struct {
	db    *sql.DB
	nowMs func() int64
}

// NewSqliteMeta 构造台账 DAO。nowMs 为 nil 时用毫秒 epoch（库里时间戳一律毫秒，不是秒）。
func NewSqliteMeta(db *sql.DB, nowMs func() int64) Meta {
	if nowMs == nil {
		nowMs = nowMillis
	}
	return &sqliteMeta{db: db, nowMs: nowMs}
}

func (m *sqliteMeta) UpsertBase(ctx context.Context, b *Base) error {
	if b == nil || b.ID == "" {
		return errNilArg("知识库 id 为空，无法写入台账")
	}
	if b.CreatedAt == 0 {
		b.CreatedAt = m.nowMs()
	}
	b.UpdatedAt = m.nowMs()
	if b.Status == "" {
		b.Status = BaseStatusEmpty
	}
	_, err := m.db.ExecContext(ctx,
		"INSERT INTO knowledge_bases("+baseCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?) "+
			"ON CONFLICT(id) DO UPDATE SET worker_id=excluded.worker_id,name=excluded.name,"+
			"source_path=excluded.source_path,server_url=excluded.server_url,status=excluded.status,"+
			"doc_count=excluded.doc_count,"+
			"chunk_count=excluded.chunk_count,last_error=excluded.last_error,"+
			"ingested_at=excluded.ingested_at,updated_at=excluded.updated_at",
		b.ID, b.WorkerID, b.Name, b.SourcePath, b.ServerURL, b.Status,
		b.DocCount, b.ChunkCount, b.LastError, b.IngestedAt, b.CreatedAt, b.UpdatedAt)
	return err
}

func (m *sqliteMeta) GetBase(ctx context.Context, id string) (*Base, error) {
	if id == "" {
		return nil, nil
	}
	row := m.db.QueryRowContext(ctx, "SELECT "+baseCols+" FROM knowledge_bases WHERE id=?", id)
	b, err := scanBase(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (m *sqliteMeta) ListBases(ctx context.Context, workerID string) ([]*Base, error) {
	rows, err := m.db.QueryContext(ctx,
		"SELECT "+baseCols+" FROM knowledge_bases WHERE worker_id=? ORDER BY name ASC", workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Base
	for rows.Next() {
		b, err := scanBase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (m *sqliteMeta) DeleteBase(ctx context.Context, id string) error {
	if id == "" {
		return errNilArg("知识库 id 为空，无法删除台账")
	}
	_, err := m.db.ExecContext(ctx, "DELETE FROM knowledge_bases WHERE id=?", id)
	return err
}

func (m *sqliteMeta) PutDoc(ctx context.Context, d *Doc) error {
	if d == nil || d.ID == "" {
		return errNilArg("文档 id 为空，无法写入台账")
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = m.nowMs()
	}
	d.UpdatedAt = m.nowMs()
	if d.Status == "" {
		d.Status = DocStatusOK
	}
	manual := 0
	if d.Manual {
		manual = 1
	}
	_, err := m.db.ExecContext(ctx,
		"INSERT INTO knowledge_docs("+docCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) "+
			"ON CONFLICT(id) DO UPDATE SET kb_id=excluded.kb_id,source_path=excluded.source_path,"+
			"source_name=excluded.source_name,content_hash=excluded.content_hash,"+
			"chunk_count=excluded.chunk_count,bytes=excluded.bytes,status=excluded.status,"+
			"last_error=excluded.last_error,ingested_at=excluded.ingested_at,updated_at=excluded.updated_at,"+
			"manual=excluded.manual",
		d.ID, d.KBID, d.SourcePath, d.SourceName, d.ContentHash,
		d.ChunkCount, d.Bytes, d.Status, d.LastError, d.IngestedAt, d.CreatedAt, d.UpdatedAt, manual)
	return err
}

func (m *sqliteMeta) ListDocs(ctx context.Context, kbID string) ([]*Doc, error) {
	rows, err := m.db.QueryContext(ctx,
		"SELECT "+docCols+" FROM knowledge_docs WHERE kb_id=? ORDER BY source_path ASC", kbID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Doc
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (m *sqliteMeta) ListDocsPaged(ctx context.Context, kbID string, offset, limit int, nameFilter string) ([]*Doc, int, error) {
	if limit <= 0 {
		limit = 8
	}
	if offset < 0 {
		offset = 0
	}
	like := ""
	args := []any{kbID}
	if nameFilter != "" {
		like = " AND source_name LIKE ?"
		args = append(args, "%"+nameFilter+"%")
	}
	var total int
	if err := m.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM knowledge_docs WHERE kb_id=?"+like, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		"SELECT "+docCols+" FROM knowledge_docs WHERE kb_id=?"+like+
			" ORDER BY source_path ASC LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Doc
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

func (m *sqliteMeta) DeleteDoc(ctx context.Context, id string) error {
	if id == "" {
		return errNilArg("文档 id 为空，无法删除台账")
	}
	_, err := m.db.ExecContext(ctx, "DELETE FROM knowledge_docs WHERE id=?", id)
	return err
}

func (m *sqliteMeta) UpdateBaseProgress(ctx context.Context, kbID, status string, docCount, chunkCount int, lastError string, ingestedAt int64) error {
	if kbID == "" {
		return errNilArg("知识库 id 为空，无法更新进度")
	}
	if status == "" {
		status = BaseStatusEmpty
	}
	_, err := m.db.ExecContext(ctx,
		"UPDATE knowledge_bases SET status=?,doc_count=?,chunk_count=?,last_error=?,ingested_at=?,updated_at=? WHERE id=?",
		status, docCount, chunkCount, lastError, ingestedAt, m.nowMs(), kbID)
	return err
}

func (m *sqliteMeta) SetBaseServerURL(ctx context.Context, kbID, url string) error {
	if kbID == "" {
		return errNilArg("知识库 id 为空，无法更新向量库地址")
	}
	_, err := m.db.ExecContext(ctx, "UPDATE knowledge_bases SET server_url=?,updated_at=? WHERE id=?",
		strings.TrimSpace(url), m.nowMs(), kbID)
	return err
}

// errNilArg 台账写入的空参校验。
//
// 主键为空是调用方传错参数的程序 bug，与「环境没就位」不同源：走 Unavailable() 会被节点
// 翻译成「请安装/启动 Qdrant」这种人话提示，把 bug 说成配置问题，用户照做也修不好。
func errNilArg(msg string) error { return errors.New("知识库台账写入被拒：" + msg) }

// nowMillis 毫秒 epoch（与全仓时间戳同一货币）。
func nowMillis() int64 { return time.Now().UnixMilli() }
