// Function Graph 服务端存档（2026-11-11）。
//
// 这一段是「更多 → 自动化 → Function Graph」画布的持久化层：此前整张图只活在前端
// localStorage（FG_KEY），刷新/换机就丢、也无法在多人/多端间共享。现在把它落到服务端
// SQLite，结构刻意对齐 workflow 模块的两张表（定义表 + 目录表），便于复用同一套
// 「目录 → 画布」树形心智。
//
// 数据模型：
//   - function_graph_folders  用户自建的任意分类层级（parent_id 指回另一行，空 = 根层）
//   - function_graph_defs     一张画布（= 一份 {graph, functions, settings} 的 JSON 快照）
//
// 画布正文不拆列，统一收进 data_json：Function Graph 的图结构是前端一手定义的，后端只做
// 「整存整取」，不解析其中的节点/边语义（与 workflow 把 graph 收进 graph_json 同一思路）。
// 这样前端哪天给节点加了字段，后端无需跟着改表。
package functiongraph

import (
	"database/sql"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"
)

// Store 包住共享的 *sql.DB（与 workflow.Store 同一实例、同一连接约束：sqlite 单连接，
// rows.Next 内禁止再 Exec）。
type Store struct{ db *sql.DB }

// NewStore 构造。
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Folder 目录节点（左栏「我的画布」里的分类）。
type Folder struct {
	ID        string
	Name      string
	ParentID  string
	CreatedAt int64
	UpdatedAt int64
}

// CanvasDef 一张已保存的画布（不含正文，正文在 DataJSON）。
type CanvasDef struct {
	ID        string
	Name      string
	FolderID  string
	DataJSON  string
	CreatedAt int64
	UpdatedAt int64
}

// EnsureSchema 建表（幂等）。
func (s *Store) EnsureSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS function_graph_defs (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			folder_id TEXT NOT NULL DEFAULT '',
			data_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS function_graph_folders (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			parent_id TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_function_graph_defs_folder ON function_graph_defs(folder_id)`,
		`CREATE INDEX IF NOT EXISTS idx_function_graph_folders_parent ON function_graph_folders(parent_id)`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return err
		}
	}
	return nil
}

// ListItems 一次性取出全部目录与画布，树形装配交给前端（目录层数浅，一次性拉全更省事，
// 也避免递归 SQL 在不同 sqlite 版本上的兼容坑）。
func (s *Store) ListItems() (folders []Folder, canvases []CanvasDef, err error) {
	// 不要在开头放 `db.QueryRow(...).Err()` 之类的「探活」：QueryRow 会立刻取走连接并把打开的
	// *Rows 挂在 *Row 上，而 Row.Err() 只返回 r.err、不 Close（只有 Row.Scan 才 defer Close）。
	// 生产 DataStore 是 SetMaxOpenConns(1)，这一句会把唯一连接永久占死，下面第一句 Query 就
	// 无限排队 —— 表现为首次 tree 请求挂死、其后所有碰库路由全部排队。错误交给下面的 Query 返回。
	rows, qe := s.db.Query(`SELECT id,name,parent_id,created_at,updated_at FROM function_graph_folders ORDER BY created_at ASC`)
	if qe != nil {
		err = qe
		return
	}
	for rows.Next() {
		var f Folder
		if re := rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.CreatedAt, &f.UpdatedAt); re != nil {
			rows.Close()
			err = re
			return
		}
		folders = append(folders, f)
	}
	rows.Close()
	crows, ce := s.db.Query(`SELECT id,name,folder_id,data_json,created_at,updated_at FROM function_graph_defs ORDER BY updated_at DESC`)
	if ce != nil {
		err = ce
		return
	}
	for crows.Next() {
		var c CanvasDef
		if re := crows.Scan(&c.ID, &c.Name, &c.FolderID, &c.DataJSON, &c.CreatedAt, &c.UpdatedAt); re != nil {
			crows.Close()
			err = re
			return
		}
		canvases = append(canvases, c)
	}
	crows.Close()
	return
}

// SaveCanvas 整存一张画布：id 非空则覆盖（同名不冲突，按 id 判），空则新建并回填 id。
// name/folderId 取调用方给的值；dataJSON 是整份 {graph,functions,settings} 的 JSON 串。
func (s *Store) SaveCanvas(id, name, folderID, dataJSON string) (CanvasDef, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = genID("fgc")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "未命名画布"
	}
	now := time.Now().UnixMilli()
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM function_graph_defs WHERE id=?`, id).Scan(&exists); err != nil {
		return CanvasDef{}, err
	}
	if exists > 0 {
		if _, err := s.db.Exec(`UPDATE function_graph_defs SET name=?,folder_id=?,data_json=?,updated_at=? WHERE id=?`,
			name, folderID, dataJSON, now, id); err != nil {
			return CanvasDef{}, err
		}
	} else {
		if _, err := s.db.Exec(`INSERT INTO function_graph_defs (id,name,folder_id,data_json,created_at,updated_at) VALUES (?,?,?,?,?,?)`,
			id, name, folderID, dataJSON, now, now); err != nil {
			return CanvasDef{}, err
		}
	}
	return CanvasDef{ID: id, Name: name, FolderID: folderID, DataJSON: dataJSON, CreatedAt: now, UpdatedAt: now}, nil
}

// GetCanvas 取一张画布的正文；不存在返回 (CanvasDef{}, false, nil)。
func (s *Store) GetCanvas(id string) (CanvasDef, bool, error) {
	var c CanvasDef
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM function_graph_defs WHERE id=?`, id).Scan(&exists); err != nil {
		return c, false, err
	}
	if exists == 0 {
		return c, false, nil
	}
	err := s.db.QueryRow(`SELECT id,name,folder_id,data_json,created_at,updated_at FROM function_graph_defs WHERE id=?`, id).
		Scan(&c.ID, &c.Name, &c.FolderID, &c.DataJSON, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, false, err
	}
	return c, true, nil
}

// DeleteCanvas 删一张画布。
func (s *Store) DeleteCanvas(id string) error {
	_, err := s.db.Exec(`DELETE FROM function_graph_defs WHERE id=?`, id)
	return err
}

// folderExists 目录是否存在。QueryRow.Scan 会关掉底层 rows，单连接池下不会钉死连接。
func (s *Store) folderExists(id string) (bool, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM function_graph_folders WHERE id=?`, id).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// SaveFolder 整存一个目录：id 非空覆盖（也用于重命名/移动），空则新建并回填。
// parentID 非空＝建子目录；这里必须挡住两种坏数据，否则左栏树会「看不见」或直接递归爆栈：
//   - 父目录不存在 → 目录变成孤儿，永远渲染不出来；
//   - 父目录是自己或自己的后代 → 树里出现环，前端递归展开无限循环。
func (s *Store) SaveFolder(id, name, parentID string) (Folder, error) {
	id = strings.TrimSpace(id)
	parentID = strings.TrimSpace(parentID)
	isUpdate := id != ""
	if !isUpdate {
		id = genID("fgf")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "未命名目录"
	}
	now := time.Now().UnixMilli()
	if parentID != "" {
		if parentID == id {
			return Folder{}, fmt.Errorf("目录不能挂到自己下面")
		}
		ok, err := s.folderExists(parentID)
		if err != nil {
			return Folder{}, err
		}
		if !ok {
			return Folder{}, fmt.Errorf("父目录不存在：%s", parentID)
		}
		if isUpdate {
			desc, err := s.descendantIDs(id)
			if err != nil {
				return Folder{}, err
			}
			if desc[parentID] {
				return Folder{}, fmt.Errorf("目录不能挂到自己的子目录下")
			}
		}
	}
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM function_graph_folders WHERE id=?`, id).Scan(&exists); err != nil {
		return Folder{}, err
	}
	if exists > 0 {
		if _, err := s.db.Exec(`UPDATE function_graph_folders SET name=?,parent_id=?,updated_at=? WHERE id=?`, name, parentID, now, id); err != nil {
			return Folder{}, err
		}
	} else {
		if _, err := s.db.Exec(`INSERT INTO function_graph_folders (id,name,parent_id,created_at,updated_at) VALUES (?,?,?,?,?)`, id, name, parentID, now, now); err != nil {
			return Folder{}, err
		}
	}
	return Folder{ID: id, Name: name, ParentID: parentID, CreatedAt: now, UpdatedAt: now}, nil
}

// descendantIDs 收齐某个目录的全部后代 id（含自身），广度优先逐层展开。
// 不用递归 CTE：不同 sqlite 版本兼容性不稳；每轮 rows.Close() 之后才开下一轮查询，
// 遵守「单连接池 + rows.Next 内禁 Exec」的红线。
func (s *Store) descendantIDs(root string) (map[string]bool, error) {
	all := map[string]bool{root: true}
	frontier := []string{root}
	for len(frontier) > 0 {
		q, args := inClause(frontier)
		rows, err := s.db.Query(`SELECT id FROM function_graph_folders WHERE parent_id IN (`+q+`)`, args...)
		if err != nil {
			return nil, err
		}
		var next []string
		for rows.Next() {
			var child string
			if re := rows.Scan(&child); re != nil {
				rows.Close()
				return nil, re
			}
			if !all[child] {
				all[child] = true
				next = append(next, child)
			}
		}
		rows.Close()
		frontier = next
	}
	return all, nil
}

// RenameItem 只改名字，不碰正文/父级：画布改名若走 SaveCanvas 会把 data_json 整份覆盖掉，
// 所以专门留一条元数据更新路径。返回 found=false 表示 id 不存在。
func (s *Store) RenameItem(id, kind, name string) (bool, error) {
	var table string
	switch kind {
	case "folder":
		table = "function_graph_folders"
	case "canvas":
		table = "function_graph_defs"
	default:
		return false, fmt.Errorf("未知的条目类型：%s", kind)
	}
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if id == "" || name == "" {
		return false, fmt.Errorf("缺少参数: id / name")
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM `+table+` WHERE id=?`, id).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	if _, err := s.db.Exec(`UPDATE `+table+` SET name=?, updated_at=? WHERE id=?`,
		name, time.Now().UnixMilli(), id); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteFolder 级联删目录：连同其下所有层级子目录、以及落在这些目录里的画布一起清掉。
func (s *Store) DeleteFolder(id string) error {
	descendants, err := s.descendantIDs(id)
	if err != nil {
		return err
	}
	allIDs := make([]string, 0, len(descendants))
	for k := range descendants {
		allIDs = append(allIDs, k)
	}
	q, args := inClause(allIDs)
	if _, err := s.db.Exec(`DELETE FROM function_graph_defs WHERE folder_id IN (`+q+`)`, args...); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM function_graph_folders WHERE id IN (`+q+`)`, args...); err != nil {
		return err
	}
	return nil
}

// inClause 把字符串切片拼成 (? ,? ,?) 占位与对应参数，规避 stitching 注入（哪怕 id 是自生成）。
func inClause(ids []string) (string, []any) {
	parts := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, "?")
		args = append(args, id)
	}
	return strings.Join(parts, ","), args
}

// genID 生成主键：前缀 + 纳秒时间戳(base36) + 随机尾，避免同一毫秒并发撞车。
func genID(prefix string) string {
	return prefix + "_" + strconv.FormatInt(time.Now().UnixNano(), 36) + "_" + strconv.FormatInt(rand.Int63()&0xffff, 36)
}
