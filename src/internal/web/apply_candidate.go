package web

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
)

// loadApplyCandidate 从 <rootDir>/applypilot/candidate.json 读取 AI 求职员工档案。
//
// 没有真实档案就如实跳过本轮，绝不回落到示例身份——审核通过会真的打开招聘页提交表单，
// 拿示例数据去投递比「本轮没跑」更糟。
//
// 第二个返回值是「这一份为什么不能用」的病因：原先四种形状（文件不在／权限读不出来／
// JSON 坏掉／没有 id）全压成一句 nil，面板于是对每一种都说「无候选人配置，请去配」——
// 用户会去重写那份其实存在的档案（口径②：降级必须点名）。缺省文件不在才回空病因，
// 那才是真的「没配」。
func loadApplyCandidate(rootDir string) (*applypilot.Candidate, string) {
	if rootDir == "" {
		return nil, ""
	}
	p := filepath.Join(rootDir, common.ApplyPilotDirName, "candidate.json")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ""
		}
		return nil, "档案读不出来：" + err.Error()
	}
	var c applypilot.Candidate
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, "档案 JSON 解析失败：" + err.Error()
	}
	if c.ID == "" {
		return nil, "档案缺 id 字段（这份 candidate.json 不能当员工档案用）"
	}
	return &c, ""
}
