package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// applyCandidatePath 档案 JSON 的唯一落点：<数据根>/applypilot/candidate.json。
// 读与写共用这一处拼接（rootlayout.go 的围栏把那个字面段钉在本模块与 boards.json 那条上，
// 两处各写一遍迟早会分叉成「界面存的盘上一读没有」）。
func applyCandidatePath(rootDir string) string {
	return filepath.Join(rootDir, common.ApplyPilotDirName, "candidate.json")
}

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
	b, err := os.ReadFile(applyCandidatePath(rootDir))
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

// saveApplyCandidate 把档案写回 candidate.json（界面上「保存」的那一步，也是这模块唯一的写盘出口）。
//
// 契约：
//   - id 为空当场拒绝——loadApplyCandidate 认「缺 id」为不能用，写出去就是一份下一轮读不动的档案，
//     而用户在界面上刚看到「已保存」；
//   - 原子写盘：temp + Rename。直接 os.WriteFile 会在写一半时坏掉（进程被杀／盘满），
//     那份原本可用的档案就此变成半截 JSON——比没保存更糟；
//   - 目录不存在先建；任何一步失败都带原始错误上交，由出口点名。
func saveApplyCandidate(rootDir string, c *applypilot.Candidate) error {
	if rootDir == "" {
		return fmt.Errorf("还没定数据根，档案没处可写")
	}
	if c == nil {
		return fmt.Errorf("没有可保存的档案内容")
	}
	if c.ID == "" {
		return fmt.Errorf("档案缺 id，写出去下一轮也读不动")
	}
	dir := filepath.Join(rootDir, common.ApplyPilotDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建档案目录失败：%w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("档案序列化失败：%w", err)
	}
	p := applyCandidatePath(rootDir)
	tmp := p + ".tmp"
	// 0o600：这份档案是姓名／邮箱／电话／简历路径的集合，不该被同机其他账户读走。
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("写档案临时文件失败：%w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		// 留下半截临时文件比失败更难诊断，但删不掉也不改变结论：错误照原样上交。
		_ = os.Remove(tmp)
		return fmt.Errorf("替换档案文件失败：%w", err)
	}
	return nil
}

// applyCandidateSource 档案的「每轮现读」出口（workflow.CandidateSource 的生产实现）。
//
// 为什么交闭包而不是把 Candidate 传进去就完事：档案是盘上的一个文件，界面上「保存」只改盘、
// 不改内存里那份装配期快照。旧形状下用户配完档案点「立即运行」照样回「无候选人配置」，
// 只能重启进程——而那格空档会被读成「界面保存没生效」，真凶是快照。
//
// 检索条件必须跟着档案一起现算：只换档案不换 Query，等于用新职位的档案去搜旧关键词，
// 而摘要上写的还是抓取那一侧的关键词，两头对不上。
func applyCandidateSource(rootDir func() string) workflow.CandidateSource {
	return func() (*applypilot.Candidate, applypilot.Query, string) {
		if rootDir == nil {
			return nil, applypilot.Query{}, ""
		}
		c, cause := loadApplyCandidate(rootDir())
		if c == nil {
			return nil, applypilot.Query{}, cause
		}
		return c, applyCandidateQuery(c), ""
	}
}

// applyCandidateQuery 由档案偏好派生抓取条件（装配期与每轮现读共用这一处，别分叉成两把尺）。
func applyCandidateQuery(c *applypilot.Candidate) applypilot.Query {
	if c == nil {
		return applypilot.Query{}
	}
	return applypilot.Query{
		Keywords:  strings.Join(c.Preferences.TargetRoles, " "),
		Location:  strings.Join(c.Preferences.Locations, " "),
		Remote:    c.Preferences.RemoteOK,
		MinSalary: c.Preferences.MinSalary,
	}
}
