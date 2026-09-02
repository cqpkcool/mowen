// Package memory memory 模块唯一出口。
package memory

import (
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/memory/impl"
	"github.com/mowen/mowen-go/src/internal/memory/services"
)

// NewMemoryStore 装配记忆层（SQLite 后端）。
func NewMemoryStore(conversationDao daosvc.IConversationDao, sessionDao daosvc.IWorkerSessionDao) services.MemoryStore {
	return impl.NewSqliteMemoryStore(conversationDao, sessionDao)
}
