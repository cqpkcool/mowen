// Package agent agent 模块唯一出口（对应 Java com.mowen.chatroom.agent.AgentFactory）。
//
// 仅此一处负责把 config / dao / memory / tool 四个模块装配成可执行的 Agent。
package agent

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/agent/impl"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// Create 装配 DefaultAgent（agent 模块唯一出口，对应 Java AgentFactory.create）。
func Create(config cfg.ConfigService,
	conversationDao daosvc.IConversationDao,
	memory msvc.MemoryStore,
	tools tsvc.ToolRegistry) agentsvc.Agent {
	return impl.NewDefaultAgent(config, conversationDao, memory, tools)
}
