package dao

import "database/sql"

// NewSqliteReviewerDaos 构造评审员独立数据层的 4 个 DAO（共享同一 *sql.DB 连接）。
func NewSqliteReviewerDaos(db *sql.DB) (ReviewerDao, ReviewerRunDao, ReviewerMessageDao, ReviewerDecisionDao) {
	return &sqliteReviewerDao{db: db},
		&sqliteReviewerRunDao{db: db},
		&sqliteReviewerMessageDao{db: db},
		&sqliteReviewerDecisionDao{db: db}
}
