package groupchat

// 群聊数据层：三张自建表（gc_groups / gc_lines / gc_batches），沿用 schedule / functiongraph
// 的 EnsureSchema 范式——建表走 IF NOT EXISTS，存量库安全，不往 schema-unified.sql 加列，
// 因此不必动 migrate 的五处联动，也不吃「SELECT 漏列静默杀伤」那类风险。
//
// SQLite 单连接红线（见 internal/dao/impl/datasource.go）：本文件所有方法都在一次 Exec/Query
// 里完成，绝不「开着 rows 再 Exec」；AppendLine 先把 seq 算好再写，读方法先把 rows 收完
// 再返回。多 goroutine 同时发言由调用层的群级单轮保证串行，Store 本身不持有长事务。

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// nowMs 本包自己的毫秒时钟（common 没有统一 NowMs，各处就地 time.Now）。
func nowMs() int64 { return time.Now().UnixMilli() }

// Store 群聊存储。
type Store struct {
	db *sql.DB
}

// NewStore 构造；db 为 nil 时所有方法返回错误（handler 侧据此降级 503）。
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// EnsureSchema 建表与索引。
func (s *Store) EnsureSchema() error {
	if s == nil || s.db == nil {
		return common.ErrBadRequest("群聊存储未装配")
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS gc_groups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT 'admin',
			admin_id TEXT NOT NULL DEFAULT '',
			notice TEXT NOT NULL DEFAULT '',
			members_json TEXT NOT NULL DEFAULT '[]',
			seen_json TEXT NOT NULL DEFAULT '{}',
			seq INTEGER NOT NULL DEFAULT 0,
			paused INTEGER NOT NULL DEFAULT 0,
			idle_relays INTEGER NOT NULL DEFAULT 0,
			idle_paused INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS gc_lines (
			id TEXT PRIMARY KEY,
			group_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			who TEXT NOT NULL DEFAULT '',
			worker_id TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT '',
			text TEXT NOT NULL DEFAULT '',
			extra TEXT NOT NULL DEFAULT '',
			at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_gc_lines_group_seq ON gc_lines(group_id, seq)`,
		`CREATE TABLE IF NOT EXISTS gc_batches (
			key TEXT PRIMARY KEY,
			group_id TEXT NOT NULL,
			by_worker TEXT NOT NULL DEFAULT '',
			pending_json TEXT NOT NULL DEFAULT '[]',
			done_json TEXT NOT NULL DEFAULT '[]',
			results_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_gc_batches_group ON gc_batches(group_id)`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return err
		}
	}
	return nil
}

// scanGroup 把一行读成 Group；读到的 JSON 列坏掉时按空值处理，不让一条脏数据废掉整张列表。
func scanGroup(sc interface{ Scan(...any) error }) *Group {
	var g Group
	var membersJS, seenJS string
	var paused, idlePaused int
	err := sc.Scan(&g.ID, &g.Name, &g.Mode, &g.AdminID, &g.Notice, &membersJS, &seenJS,
		&g.Seq, &paused, &g.IdleRelays, &idlePaused, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		return nil
	}
	g.Members = []string{}
	_ = json.Unmarshal([]byte(membersJS), &g.Members)
	g.Seen = map[string]int64{}
	_ = json.Unmarshal([]byte(seenJS), &g.Seen)
	g.Paused = paused != 0
	g.IdlePaused = idlePaused != 0
	return &g
}

const groupCols = `id,name,mode,admin_id,notice,members_json,seen_json,seq,paused,idle_relays,idle_paused,created_at,updated_at`

// CreateGroup 落一个新群。
func (s *Store) CreateGroup(g *Group) error {
	if s == nil || s.db == nil {
		return common.ErrBadRequest("群聊存储未装配")
	}
	members, _ := json.Marshal(g.Members)
	seen, _ := json.Marshal(g.Seen)
	var paused, idlePaused int
	if g.Paused {
		paused = 1
	}
	if g.IdlePaused {
		idlePaused = 1
	}
	_, err := s.db.Exec(`INSERT INTO gc_groups (`+groupCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.Name, g.Mode, g.AdminID, g.Notice, string(members), string(seen),
		g.Seq, paused, g.IdleRelays, idlePaused, g.CreatedAt, g.UpdatedAt)
	return err
}

// GetGroup 按 ID 取群，不存在返回 (nil, nil)。
func (s *Store) GetGroup(id string) (*Group, error) {
	if s == nil || s.db == nil {
		return nil, common.ErrBadRequest("群聊存储未装配")
	}
	row := s.db.QueryRow(`SELECT `+groupCols+` FROM gc_groups WHERE id=?`, id)
	g := scanGroup(row)
	if g == nil {
		return nil, nil
	}
	return g, nil
}

// ListGroups 列全部群（按创建时间倒序）。
func (s *Store) ListGroups() ([]*Group, error) {
	if s == nil || s.db == nil {
		return nil, common.ErrBadRequest("群聊存储未装配")
	}
	rows, err := s.db.Query(`SELECT ` + groupCols + ` FROM gc_groups ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Group{}
	for rows.Next() {
		if g := scanGroup(rows); g != nil {
			out = append(out, g)
		}
	}
	return out, rows.Err()
}

// UpdateGroup 覆盖式更新可编辑字段（name/mode/admin/notice/members/paused/seen/seq）。
func (s *Store) UpdateGroup(g *Group) error {
	if s == nil || s.db == nil {
		return common.ErrBadRequest("群聊存储未装配")
	}
	members, _ := json.Marshal(g.Members)
	seen, _ := json.Marshal(g.Seen)
	var paused, idlePaused int
	if g.Paused {
		paused = 1
	}
	if g.IdlePaused {
		idlePaused = 1
	}
	_, err := s.db.Exec(`UPDATE gc_groups SET name=?,mode=?,admin_id=?,notice=?,members_json=?,seen_json=?,
		seq=?,paused=?,idle_relays=?,idle_paused=?,updated_at=? WHERE id=?`,
		g.Name, g.Mode, g.AdminID, g.Notice, string(members), string(seen),
		g.Seq, paused, g.IdleRelays, idlePaused, g.UpdatedAt, g.ID)
	return err
}

// DeleteGroup 删群及级联的账本与批次（三个独立 Exec，一张失败不影响其余——与 DeleteRun 同口径）。
func (s *Store) DeleteGroup(id string) error {
	if s == nil || s.db == nil {
		return common.ErrBadRequest("群聊存储未装配")
	}
	var first error
	for _, st := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM gc_lines WHERE group_id=?`, []any{id}},
		{`DELETE FROM gc_batches WHERE group_id=?`, []any{id}},
		{`DELETE FROM gc_groups WHERE id=?`, []any{id}},
	} {
		if _, err := s.db.Exec(st.sql, st.args...); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// NextSeq 原子地取下一行号并推进群 seq（UPDATE ... RETURNING 用不上：SQLite 版本不一定够新）。
// 单连接上一次 Exec 一次 QueryRow 之间别的 goroutine 可能插队，所以这里用事务串行化。
func (s *Store) NextSeq(groupID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, common.ErrBadRequest("群聊存储未装配")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var seq int64
	if err = tx.QueryRow(`SELECT seq FROM gc_groups WHERE id=?`, groupID).Scan(&seq); err != nil {
		return 0, err
	}
	seq++
	if _, err = tx.Exec(`UPDATE gc_groups SET seq=? WHERE id=?`, seq, groupID); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return seq, nil
}

// AppendLine 追加一行账本（seq 由 NextSeq 取）。
func (s *Store) AppendLine(line *Line) (*Line, error) {
	if s == nil || s.db == nil {
		return nil, common.ErrBadRequest("群聊存储未装配")
	}
	seq, err := s.NextSeq(line.GroupID)
	if err != nil {
		return nil, err
	}
	if line.ID == "" {
		line.ID = common.IDWorker()
	}
	line.Seq = seq
	if line.At == 0 {
		line.At = nowMs()
	}
	if line.Extra == "" {
		line.Extra = "{}"
	}
	_, err = s.db.Exec(`INSERT INTO gc_lines (id,group_id,seq,who,worker_id,kind,text,extra,at)
		VALUES (?,?,?,?,?,?,?,?,?)`, line.ID, line.GroupID, line.Seq, line.Who, line.WorkerID,
		line.Kind, line.Text, line.Extra, line.At)
	if err != nil {
		return nil, err
	}
	return line, nil
}

const lineCols = `id,group_id,seq,who,worker_id,kind,text,extra,at`

func scanLine(sc interface{ Scan(...any) error }) *Line {
	var l Line
	if err := sc.Scan(&l.ID, &l.GroupID, &l.Seq, &l.Who, &l.WorkerID, &l.Kind, &l.Text, &l.Extra, &l.At); err != nil {
		return nil
	}
	return &l
}

// LinesSince 读 seq > since 的行（升序），limit<=0 时不限制。
func (s *Store) LinesSince(groupID string, since int64, limit int) ([]*Line, error) {
	if s == nil || s.db == nil {
		return nil, common.ErrBadRequest("群聊存储未装配")
	}
	sqlText := `SELECT ` + lineCols + ` FROM gc_lines WHERE group_id=? AND seq>? ORDER BY seq ASC`
	args := []any{groupID, since}
	if limit > 0 {
		sqlText += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Line{}
	for rows.Next() {
		if l := scanLine(rows); l != nil {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// LinesRange 读 [from,to] 区间的行（升序），供账本回溯。
func (s *Store) LinesRange(groupID string, from, to int64) ([]*Line, error) {
	if s == nil || s.db == nil {
		return nil, common.ErrBadRequest("群聊存储未装配")
	}
	rows, err := s.db.Query(`SELECT `+lineCols+` FROM gc_lines WHERE group_id=? AND seq>=? AND seq<=? ORDER BY seq ASC`,
		groupID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Line{}
	for rows.Next() {
		if l := scanLine(rows); l != nil {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// LastLines 读最后 n 行（返回时已是升序）。
func (s *Store) LastLines(groupID string, n int) ([]*Line, error) {
	if s == nil || s.db == nil {
		return nil, common.ErrBadRequest("群聊存储未装配")
	}
	if n <= 0 {
		n = LogMax
	}
	rows, err := s.db.Query(`SELECT `+lineCols+` FROM gc_lines WHERE group_id=? ORDER BY seq DESC LIMIT ?`, groupID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Line{}
	for rows.Next() {
		if l := scanLine(rows); l != nil {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, rows.Err()
}

// SaveBatch 写/更新一个批次。
func (s *Store) SaveBatch(b *Batch) error {
	if s == nil || s.db == nil {
		return common.ErrBadRequest("群聊存储未装配")
	}
	pending, _ := json.Marshal(b.Pending)
	done, _ := json.Marshal(b.Done)
	results, _ := json.Marshal(b.Results)
	_, err := s.db.Exec(`INSERT INTO gc_batches (key,group_id,by_worker,pending_json,done_json,results_json,created_at)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET pending_json=excluded.pending_json,
		done_json=excluded.done_json, results_json=excluded.results_json`,
		b.Key, b.GroupID, b.By, string(pending), string(done), string(results), b.Created)
	return err
}

// DeleteBatch 删批次。
func (s *Store) DeleteBatch(key string) error {
	if s == nil || s.db == nil {
		return common.ErrBadRequest("群聊存储未装配")
	}
	_, err := s.db.Exec(`DELETE FROM gc_batches WHERE key=?`, key)
	return err
}

// transcriptLine 把一行渲染成给模型看的文本（DS-Bot transcript 的简化版）。
func transcriptLine(l *Line) string {
	who := l.Who
	if who == "" {
		who = "User"
	}
	text := strings.TrimSpace(l.Text)
	if text == "" {
		return "[" + who + " sent no text]"
	}
	return who + ": " + text
}
