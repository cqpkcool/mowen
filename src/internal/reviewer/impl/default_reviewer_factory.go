package impl

import (
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	bgsvc "github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/reviewer/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// DefaultReviewerFactory 按评审员元信息构造 ReviewerAgent（工厂类）。
type DefaultReviewerFactory struct {
	config  config.ConfigService
	tools   tsvc.ToolRegistry
	convDao daosvc.IConversationDao
	bg      bgsvc.IBackgroundStore
}

var _ services.ReviewerFactory = (*DefaultReviewerFactory)(nil)

// NewDefaultReviewerFactory 构造。
func NewDefaultReviewerFactory(config config.ConfigService, tools tsvc.ToolRegistry,
	convDao daosvc.IConversationDao, bg bgsvc.IBackgroundStore) *DefaultReviewerFactory {
	return &DefaultReviewerFactory{config: config, tools: tools, convDao: convDao, bg: bg}
}

// New 按评审员元信息构造独立 ReviewerAgent。
func (f *DefaultReviewerFactory) New(reviewer *model.Reviewer) services.ReviewerAgent {
	return &DefaultReviewerAgent{
		reviewer: reviewer,
		config:   f.config,
		tools:    f.tools,
		convDao:  f.convDao,
		bg:       f.bg,
	}
}
