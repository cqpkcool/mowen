// Package dao 持久化模块工厂：本模块内唯一允许 new impl.* 的位置。
package dao

import (
	"database/sql"

	"github.com/mowen/mowen-go/src/internal/compression"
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
	Artifacts     services.IReviewArtifactDao
	Teams         services.ITeamDao
	TeamMembers   services.ITeamMemberDao
	// Orchestration 团队编排派发记录 DAO（team_runs / team_run_items）。
	Orchestration services.IOrchestrationDao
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
		Artifacts:     impl.NewReviewArtifactDao(store),
		Teams:         impl.NewTeamDao(store),
		TeamMembers:   impl.NewTeamMemberDao(store),
		Orchestration: impl.NewOrchestrationDao(store),
	}
	// 幂等播种内置数据
	f.RolePresets.EnsureBuiltIns()
	f.ModelConfigs.EnsureBuiltIns()
	// 压缩快照持久化接线：Record 落 context_compression 表，Get 优先读库（跨重启耐久）。
	compression.SetPersister(
		func(sessionID string, s *compression.Snapshot) {
			f.Conversations.UpsertCompression(&services.ContextCompression{
				SessionID:         sessionID,
				Compressed:        s.Compressed,
				Count:             s.Count,
				LastDropped:       s.LastDropped,
				LastShrunk:        s.LastShrunk,
				LastCompacted:     s.LastCompacted,
				LastEstimatedChars: s.LastEstimatedChars,
				LastBudgetChars:   s.LastBudgetChars,
				LastAt:            s.LastAt,
			})
		},
		func(sessionID string) *compression.Snapshot {
			c := f.Conversations.GetCompression(sessionID)
			if c == nil {
				return nil
			}
			return &compression.Snapshot{
				Compressed:         c.Compressed,
				Count:              c.Count,
				LastDropped:        c.LastDropped,
				LastShrunk:         c.LastShrunk,
				LastCompacted:      c.LastCompacted,
				LastEstimatedChars: c.LastEstimatedChars,
				LastBudgetChars:    c.LastBudgetChars,
				LastAt:             c.LastAt,
			}
		},
	)
	return f, nil
}

// Close 关闭连接池。
func (f *Factory) Close() error { return f.store.Close() }

// DBPath 返回数据库绝对路径。
func (f *Factory) DBPath() string { return f.store.DBPath() }

// DB 暴露底层 *sql.DB，供独立数据层包（如 src/internal/reviewer/dao）注入使用。
func (f *Factory) DB() *sql.DB { return f.store.DB() }
