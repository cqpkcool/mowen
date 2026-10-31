package web

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// loadApplyCandidate 从 <rootDir>/applypilot/candidate.json 读取 AI 求职员工档案；
// 文件缺失或解析失败时回退到 defaultApplyCandidate，保证流水线始终有主体可跑。
//
// 生产环境应在该路径放置真实档案（结构化 Candidate JSON，见 applypilot.Candidate），
// 工作流「自动投简历」才会真正基于候选人技能/偏好去发现与评分职位。
func loadApplyCandidate(rootDir string) *applypilot.Candidate {
	if rootDir != "" {
		p := filepath.Join(rootDir, "applypilot", "candidate.json")
		if b, err := os.ReadFile(p); err == nil {
			var c applypilot.Candidate
			if json.Unmarshal(b, &c) == nil && c.ID != "" {
				return &c
			}
		}
	}
	return defaultApplyCandidate()
}

// defaultApplyCandidate 内置示例候选人（仅用于让流水线可演示；生产应替换为真实档案文件）。
func defaultApplyCandidate() *applypilot.Candidate {
	return &applypilot.Candidate{
		ID:         "default",
		Name:       "默认 AI 求职员工",
		Title:      "后端工程师",
		YearsExp:   5,
		Skills:     []string{"Go", "PostgreSQL", "Redis", "Kafka", "分布式"},
		ResumeText: "熟悉 Go 与 PostgreSQL，使用 Redis 做缓存、Kafka 做消息队列，有分布式系统经验。",
		Preferences: applypilot.Prefs{
			TargetRoles: []string{"后端", "Go"},
			Locations:   []string{"远程", "北京", "上海"},
			RemoteOK:    true,
			MinSalary:   300000,
			MinScore:    0.6,
		},
		Status: "active",
	}
}
