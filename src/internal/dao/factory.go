// Package dao 持久化模块工厂：本模块内唯一允许 new impl.* 的位置。
package dao

import (
	"database/sql"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// Factory 持久化模块装配点：持有共享 DataStore 与全部 DAO。
type Factory struct {
	store         *impl.DataStore
	Workers       services.IWorkersDao
	Sessions      services.IWorkerSessionDao
	Conversations services.IConversationDao
	RolePresets   services.IRolePresetDao
	ModelConfigs  services.IModelConfigDao
	Tasks         services.ITaskDao
	Cycles        services.IReviewCycleDao
	Verdicts      services.IReviewVerdictDao
}

// NewFactory 打开数据库并装配全部 DAO，确保内置种子（角色预设 / 模型配置）已初始化。
func NewFactory(dbPath string) (*Factory, error) {
	store, err := impl.NewDataStore(dbPath)
	if err != nil {
		return nil, err
	}
	f := &Factory{
		store:         store,
		Workers:       impl.NewWorkersDao(store),
		Sessions:      impl.NewWorkerSessionDao(store),
		Conversations: impl.NewConversationDao(store),
		RolePresets:   impl.NewRolePresetDao(store),
		ModelConfigs:  impl.NewModelConfigDao(store),
		Tasks:         impl.NewTaskStore(store),
		Cycles:        impl.NewReviewCycleDao(store),
		Verdicts:      impl.NewReviewVerdictDao(store),
	}
	// 幂等播种内置数据
	f.RolePresets.EnsureBuiltIns()
	f.ModelConfigs.EnsureBuiltIns()
	// 这里过去有一段 compression.SetPersister(...)：把那份进程内快照 map 的读写适配器接到
	// compression_snapshots 表上。快照包退场后这张表的唯一读者/写者都没了，
	// 会话级用量改走 messages_compactions（见 ConversationDao.GetContextUsage）。
	return f, nil
}

// Close 关闭连接池。
func (f *Factory) Close() error { return f.store.Close() }

// DBPath 返回数据库绝对路径。
func (f *Factory) DBPath() string { return f.store.DBPath() }

// DB 暴露底层 *sql.DB，供独立数据层包（如 src/internal/reviewer/dao）注入使用。
func (f *Factory) DB() *sql.DB { return f.store.DB() }
