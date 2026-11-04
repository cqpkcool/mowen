package applypilot

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
)

// SiteFlow 一个招聘源适配一份「在该站上真跑通过」的浏览器操作序列。
//
// 源对照：参考项目 ApplyPilot 的 successful_paths（~/.applypilot/successful_paths/{slug}.json，
// 形状 {ats_slug, captured_at, job_url, duration_ms, steps:[{tool, summary}]}，60 步上限）。
// 与那份的三点差别，按本项目的口径改过：
//   - 键是 (workflow_id, node_id)，不是站点 slug——同一站点可以被两个画布节点各配一份；
//   - 只有真跑通才落 ready，失败/进行中都留在行里并带病因（口径②「降级必须点名」，
//     参考项目那种「30 天过期就静默丢弃」在这里等于把病因抹掉，所以只记 proven_at 供界面显示年龄）；
//   - steps 不只是 {tool, summary} 的备忘文本，而是可回放的调用参数（Q-5 用 chromedp 逐步执行）。
type SiteFlow struct {
	ID         string     `json:"id"`
	WorkflowID string     `json:"workflow_id"`
	NodeID     string     `json:"node_id"`
	Site       string     `json:"site"`     // 站点域名，如 zhipin.com
	URL        string     `json:"url"`      // 招聘源入口 URL（用户在节点里录的那一条）
	Keywords   string     `json:"keywords"` // 生成时用的搜索词
	City       string     `json:"city"`
	Status     string     `json:"status"` // SiteFlowGenerating / Ready / Failed
	Steps      []SiteStep `json:"steps"`
	JobURL     string     `json:"job_url"`     // 验证那一次实际打开的职位入口
	ResumePath string     `json:"resume_path"` // 验证那一次上传的简历原件
	Cause      string     `json:"cause"`       // 失败或降级时的病因（ready 时为空）
	CreatedAt  int64      `json:"created_at"`
	ProvenAt   int64      `json:"proven_at"` // 真跑通的时刻；0 = 还没通过
	RunCount   int        `json:"run_count"` // 回放成功过几次（界面据此说「这份序列已被验证 N 次」）
	// StepsCause 只在「这一次读」里坏掉时填，库里没有这一列：那一行的 steps_json 解析不出来。
	// 它必须挂在行上，不能只在整表末尾说一句——否则界面拿到的是 status=ready + 空步骤，
	// 角标照旧画绿色的「已验证 0 步」，等于把一次坏读洗成「这份序列只有 0 步」。
	StepsCause string `json:"-"`
}

// SiteStep 序列里的一步：一个浏览器工具 + 它的参数。
type SiteStep struct {
	Tool    string            `json:"tool"`           // browser_navigate / browser_click / browser_type / browser_upload …
	Summary string            `json:"summary"`        // 这一步在干什么（人读）
	Args    map[string]string `json:"args,omitempty"` // 传给工具的参数（selector / text / file_path …）
}

// 站点工作流的状态机。generating 与 failed 都必须带 cause 或至少能被界面读到，
// 只有 ready 表示「这个招聘源已经适配成功」。
const (
	SiteFlowGenerating = "generating"
	SiteFlowReady      = "ready"
	SiteFlowFailed     = "failed"
)

// MaxSiteFlowSteps 一份序列能进库里那一格的步数上限。源对照：参考项目同样按 60 步截尾——
// 一长串滚动/等待的探索步不该被当成「这个站点的投递流程」反复回放。
// 本项目改成超了整份拒收（口径②）：截尾留下的那半截是从某个页面中间开始的，回放时前面的页面
// 从没打开过、选择器点不到东西，而库里那行照旧写 ready、角标照旧画「已验证 60 步」。
const MaxSiteFlowSteps = 60

// ErrSiteFlowStoreNil 没有接存储时的显式错误：不许退化成「库里没这一份」，
// 否则装配漏接会读成「用户还没生成工作流」。
var ErrSiteFlowStoreNil = errors.New("站点工作流存储未装配")

// SiteFlowStore 站点工作流的读写面。刻意不塞进 Repo 接口：Repo 有三份实现
// （SQLiteRepo / workflow.MemRepo / 测试桩），加方法会波及全部投递语义的调用点，
// 而这一族只服务「生成—适配—回放」这条新链。
type SiteFlowStore interface {
	// SaveSiteFlow 落一份：按 (workflow_id, node_id) 认行，存在则整行覆盖，不存在则插入。
	SaveSiteFlow(f *SiteFlow) error
	// SiteFlowForNode 三态读法（与本项目 by-id 单行读的统一口径一致）：
	// (行, true, nil)=读到；(nil, false, nil)=库里确实没有这一份；(nil, false, err)=现在读不出来。
	SiteFlowForNode(workflowID, nodeID string) (*SiteFlow, bool, error)
	// ListSiteFlows 列出一条工作流上所有招聘源的适配结果（按节点顺序）。
	ListSiteFlows(workflowID string) ([]*SiteFlow, error)
	// DeleteSiteFlowsByWorkflow 删工作流时连带清掉它的站点序列，别留孤儿行。
	DeleteSiteFlowsByWorkflow(workflowID string) error
}

// siteFlowColumns 读写共用的一份列序，避免 Scan 与 INSERT 两处各写一遍而漂移。
const siteFlowColumns = `id, workflow_id, node_id, site, url, keywords, city, status,
		steps_json, job_url, resume_path, cause, created_at, proven_at, run_count`

// EnsureSiteFlowSchema 单独建 ap_site_flows（幂等）。
//
// 拆出来而不是塞进 EnsureSchema 的 stmts 里，是为了让「新链的表」能被单测单独建：
// 站点工作流的判据不需要 candidates/jobs 那五张表。
func (r *SQLiteRepo) EnsureSiteFlowSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS ap_site_flows (
			id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL DEFAULT '', node_id TEXT NOT NULL DEFAULT '',
			site TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '', keywords TEXT NOT NULL DEFAULT '',
			city TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '',
			steps_json TEXT NOT NULL DEFAULT '[]', job_url TEXT NOT NULL DEFAULT '',
			resume_path TEXT NOT NULL DEFAULT '', cause TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0, proven_at INTEGER NOT NULL DEFAULT 0,
			run_count INTEGER NOT NULL DEFAULT 0,
			UNIQUE(workflow_id, node_id)
		)`,
	}
	for _, st := range stmts {
		if _, err := r.db.Exec(st); err != nil {
			return common.ErrInternal("建站点工作流表失败: "+st, err)
		}
	}
	return nil
}

// SaveSiteFlow 整行覆盖式落库（upsert 靠 UNIQUE(workflow_id,node_id)：先按业务键试更新，
// 一行没动着才插入）。ID 为空时现生成，与 SaveCandidate 同一口径。
func (r *SQLiteRepo) SaveSiteFlow(f *SiteFlow) error {
	if f == nil {
		return nil
	}
	if strings.TrimSpace(f.WorkflowID) == "" || strings.TrimSpace(f.NodeID) == "" {
		return common.ErrInternal("站点工作流缺 workflow_id/node_id", nil)
	}
	if f.ID == "" {
		f.ID = common.IDOf("sf")
	}
	if f.CreatedAt == 0 {
		f.CreatedAt = nowMs()
	}
	steps, err := json.Marshal(f.Steps)
	if err != nil {
		return common.ErrInternal("站点工作流步骤序列化失败", err)
	}
	if len(f.Steps) > MaxSiteFlowSteps {
		// 宁可这一份不落库也不交出半截序列；调用方（生成收尾那一路）会把这句病因写进 failed 行。
		return common.ErrInternal("这份站点序列有 "+strconv.Itoa(len(f.Steps))+" 步，超过一格的容量 "+
			strconv.Itoa(MaxSiteFlowSteps)+" 步，整份拒收（截成最后 60 步会让回放从一个从没打开过的页面中间开始）", nil)
	}
	res, err := r.db.Exec(`UPDATE ap_site_flows SET
			id=?, site=?, url=?, keywords=?, city=?, status=?, steps_json=?, job_url=?,
			resume_path=?, cause=?, created_at=?, proven_at=?, run_count=?
		WHERE workflow_id=? AND node_id=?`,
		f.ID, f.Site, f.URL, f.Keywords, f.City, f.Status, string(steps), f.JobURL,
		f.ResumePath, f.Cause, f.CreatedAt, f.ProvenAt, f.RunCount, f.WorkflowID, f.NodeID)
	if err != nil {
		return common.ErrInternal("更新站点工作流失败", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return common.ErrInternal("站点工作流更新行数读不出来", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := r.db.Exec(`INSERT INTO ap_site_flows (`+siteFlowColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		f.ID, f.WorkflowID, f.NodeID, f.Site, f.URL, f.Keywords, f.City, f.Status, string(steps),
		f.JobURL, f.ResumePath, f.Cause, f.CreatedAt, f.ProvenAt, f.RunCount); err != nil {
		return common.ErrInternal("写入站点工作流失败", err)
	}
	return nil
}

// SiteFlowForNode 见 SiteFlowStore。steps_json 坏掉时整行按「读不出来」上交，
// 不交出半截序列——回放半截序列会在那个站上点错按钮。
func (r *SQLiteRepo) SiteFlowForNode(workflowID, nodeID string) (*SiteFlow, bool, error) {
	row := r.db.QueryRow(`SELECT `+siteFlowColumns+` FROM ap_site_flows WHERE workflow_id=? AND node_id=?`,
		workflowID, nodeID)
	f := &SiteFlow{}
	var stepsJSON string
	if err := row.Scan(&f.ID, &f.WorkflowID, &f.NodeID, &f.Site, &f.URL, &f.Keywords, &f.City,
		&f.Status, &stepsJSON, &f.JobURL, &f.ResumePath, &f.Cause, &f.CreatedAt, &f.ProvenAt, &f.RunCount); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, common.ErrInternal("站点工作流读不出来", err)
	}
	if err := json.Unmarshal([]byte(stepsJSON), &f.Steps); err != nil {
		return nil, false, common.ErrInternal("站点工作流步骤读不出来（"+f.ID+"）", err)
	}
	return f, true, nil
}

// ListSiteFlows 按 created_at 稳定列出；同毫秒时按 id 兜序，别让顺序在两次读之间漂。
func (r *SQLiteRepo) ListSiteFlows(workflowID string) ([]*SiteFlow, error) {
	rows, err := r.db.Query(`SELECT `+siteFlowColumns+` FROM ap_site_flows WHERE workflow_id=? ORDER BY created_at, id`, workflowID)
	if err != nil {
		return nil, common.ErrInternal("站点工作流列表读不出来", err)
	}
	defer rows.Close()
	var out []*SiteFlow
	var bad []string
	for rows.Next() {
		f := &SiteFlow{}
		var stepsJSON string
		if err := rows.Scan(&f.ID, &f.WorkflowID, &f.NodeID, &f.Site, &f.URL, &f.Keywords, &f.City,
			&f.Status, &stepsJSON, &f.JobURL, &f.ResumePath, &f.Cause, &f.CreatedAt, &f.ProvenAt, &f.RunCount); err != nil {
			return nil, common.ErrInternal("站点工作流列表读不出来", err)
		}
		if err := json.Unmarshal([]byte(stepsJSON), &f.Steps); err != nil {
			// 单行坏不拖垮整表：记下 id，末尾点名。列表页要能显示「这一份读不出来」。
			// 记下 id（整表末尾那一句只说得出「有几份坏了」），同时把这行标坏，
			// 让界面能单独画坏那一枚节点的角标。
			bad = append(bad, f.ID)
			f.Steps = nil
			f.StepsCause = "库里这一行的步骤读不出来（" + err.Error() + "）"
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, common.ErrInternal("站点工作流列表读到一半坏了", err)
	}
	if len(bad) > 0 {
		return out, common.ErrInternal("有 "+strconv.Itoa(len(bad))+" 份站点工作流的步骤读不出来（"+strings.Join(bad, "、")+"）", nil)
	}
	return out, nil
}

// DeleteSiteFlowsByWorkflow 连带删除。删不掉要报错：留着孤儿行，下次同名新建的工作流
// 会读到上一份的序列（与 workflow_defs 那条「删干净」的口径一致）。
func (r *SQLiteRepo) DeleteSiteFlowsByWorkflow(workflowID string) error {
	if _, err := r.db.Exec(`DELETE FROM ap_site_flows WHERE workflow_id=?`, workflowID); err != nil {
		return common.ErrInternal("删除站点工作流失败", err)
	}
	return nil
}

// SiteFlowSettleCause 启动清扫替那一行写的病因，单一出处（界面、围栏与 e2e 都引这一枚句子串）。
//
// 三个半句缺一条就要么谎报、要么断路：
//   - 「不是真的在生成」把这一行从「还在跑」那一档里摘出来（口径②：降级必须点名，不许挂在进度上）；
//   - 「这个进程是在那一轮跑完之前重启过的」说得出为什么只有重启之后才见到它；
//   - 「右击…重新生成」给出退路——每一条退化都配一句「怎么收回来」。
const SiteFlowSettleCause = "上一轮生成没走完：这个进程是在那一轮跑完之前重启过的，" +
	"收尾那一步没机会写这一行，所以它不是真的在生成。右击卡片右侧那枚输出接口重新生成一份。"

// SettleStaleSiteFlowGenerating 启动时把库里残留的 status=generating 行收成 failed 并点名病因。
//
// 为什么这批一律算死的（这条判据的全部根据）：generating 只由 Generate 写下
// （internal/workflow/site_flow_gen.go 派发之前那一笔 SaveSiteFlow），而派发只在同一个进程里发生；
// 装配这一段跑在 HTTP 服务开始接请求之前，数据根又由单实例锁互斥
// （internal/app/impl.go 的 instancelock.Acquire）—— 此刻不可能有另一枚进程在替这一行跑那一轮。
// 正常路径由生成收尾 finish 写 ready/failed，唯一漏下 generating 的途径是进程被杀或崩溃：
// 那之后没人再写这一行，角标永远挂在「生成中」、属性窗那句「跑完自动更新」成了没人认领的谎话，
// 投递每一轮也照旧报「还在生成（跑完会自动把序列写回库里）」（runner_siteflow.go 那一档）而不是一次失败。
// 与 dao/impl 的 settleStaleTraceRunning 同一形状：只扫这一种状态，扫过就不再命中（幂等）。
//
// 刻意不动 ready 与 failed：那两档的病因已经说过一次真相，重启不该把「上次失败：…」洗成别的。
func (r *SQLiteRepo) SettleStaleSiteFlowGenerating() (int, error) {
	res, err := r.db.Exec(`UPDATE ap_site_flows SET status=?, cause=? WHERE status=?`,
		SiteFlowFailed, SiteFlowSettleCause, SiteFlowGenerating)
	if err != nil {
		return 0, common.ErrInternal("站点工作流残留的「生成中」行收不动", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, common.ErrInternal("站点工作流清扫的行数读不出来", err)
	}
	return int(n), nil
}
