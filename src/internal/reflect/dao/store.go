package dao

import "database/sql"

// NewSqliteReflectDaos 构造反思模块的全部 6 个 DAO（共享同一 *sql.DB 连接）。
//
// 与评审员深抽包（src/internal/reviewer/dao）一致：DAO 层直接持有 *sql.DB，
// 不经由 NewFactory 的具名 DAO 字段。本工厂由 cmd/server/main.go 在装配点调用，
// 传入 factory.DB()（与 memory / conversation 同一底层库，故 CloneMessages 对记忆层可见）。
func NewSqliteReflectDaos(db *sql.DB) (GraphDao, NodeDao, EdgeDao, RunDao, NodeRunDao, ReflectionDao) {
	return &sqliteGraphDao{db: db},
		&sqliteNodeDao{db: db},
		&sqliteEdgeDao{db: db},
		&sqliteRunDao{db: db},
		&sqliteNodeRunDao{db: db},
		&sqliteReflectionDao{db: db}
}
