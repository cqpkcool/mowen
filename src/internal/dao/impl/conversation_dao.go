package impl

import (
	"database/sql"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// uploadNamesFromAttachmentJSON 从一条 attachments_json（JSON 数组）里抽出 uploads 文件名。
//
// 只收 /uploads/<name> 形状，且 name 不带 / \ : 与 ..（防止清场时越权删到 uploads 目录之外的文件）。
// 收不进去的（空串、非 uploads 路径、内联 data:、外部 http(s) 链接）一律放过——清场只动本端
// 上传的那一批文件，工作区文件（/files/...）与外部资源不归这次清场管。
// 返回去重后的文件名列表（不含目录，只有 up_xxx.ext 这一截）。
func uploadNamesFromAttachmentJSON(raw string) []string {
	if raw == "" {
		return nil
	}
	arr := jsonx.ParseArray(raw)
	if arr == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, o := range arr.Objects() {
		u := o.Str("url")
		if !strings.HasPrefix(u, "/uploads/") {
			continue
		}
		name := u[len("/uploads/"):]
		// 去掉查询串 / 片段（/uploads/up_1.pdf?x=1 → up_1.pdf），与 handler.uploadsNameOf 同一口径。
		if i := strings.IndexAny(name, "?#"); i >= 0 {
			name = name[:i]
		}
		if name == "" || strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") {
			continue
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// convLog 包级日志（避免各处重复 LogOf）。
var convLog = common.LogOf("SqliteConversationDao")

const messageCols = "id,session_id,task_id,role,source,source_name,content,images_json,attachments_json,tool_calls,tool_call_id,name,reasoning,trace_json,files_json,tokens,in_context,seq,created_at"

// chatLogCols chat_events 列列表（含执行轨迹行字段 name/guid/parent_id/status/round）。
const chatLogCols = "id,session_id,task_id,role,content,rendered,seq,created_at,name,guid,parent_id,status,reasoning,round"

// traceRoleExclusion 聊天记录查询排除「执行轨迹行」的 SQL 片段。
// chat_events 同时承载两类数据：聊天展示副本 + 执行轨迹行（trace_node/trace_output/trace_edge）。
// 任何面向「聊天内容」的消费方（历史兜底等）都必须过滤轨迹行，否则轨迹会混进消息流。
const traceRoleExclusion = " AND role NOT IN ('trace_node','trace_output','trace_edge')"

// traceTraceRoleFilter 只取「执行轨迹行」的 SQL 片段（与 traceRoleExclusion 互补）。
const traceTraceRoleFilter = " AND role IN ('trace_node','trace_output','trace_edge')"

// ConversationDao 持久化层实现：会话子表（messages / chat_events / round_traces / context_archives /
// compression 快照）。
//
// 所有写入都做「父行存在性」前置校验：会话可能在对话进行中被删除，
// 此时静默跳过而不是抛外键异常——对话主链路的健壮性优先于这条落库记录。
type ConversationDao struct {
	ds  *DataStore
	log *common.Log
}

var _ services.IConversationDao = (*ConversationDao)(nil)

// NewConversationDao 构造。
func NewConversationDao(ds *DataStore) *ConversationDao {
	return &ConversationDao{ds: ds, log: common.LogOf("SqliteConversationDao")}
}

// sessionExists 会话父行是否存在（含已软删——软删保留父行，写入仍安全）。
func (d *ConversationDao) sessionExists(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	exists := false
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(
			"SELECT 1 FROM worker_sessions WHERE id=? LIMIT 1", sessionID).Scan(&exists)
	})
	return exists
}

// prefixCols 给列列表加表前缀（用于 JOIN 查询）。
func prefixCols(prefix, cols string) string {
	var out []string
	for _, c := range splitColumnList(cols) {
		out = append(out, prefix+"."+c)
	}
	r := ""
	for i, c := range out {
		if i > 0 {
			r += ","
		}
		r += c
	}
	return r
}

func splitColumnList(cols string) []string {
	var out []string
	start := 0
	for i := 0; i < len(cols); i++ {
		if cols[i] == ',' {
			out = append(out, cols[start:i])
			start = i + 1
		}
	}
	out = append(out, cols[start:])
	return out
}

// orEmpty2 若空串则使用默认值（用于 tools_called 等需默认 "[]" 的字段）。
func orEmpty2(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
