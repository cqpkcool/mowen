package impl

import (
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// v19OldResumeTplSignature 旧出厂图「简历模板助手」的节点身份多重集（类型 + 画布上的名字）。
//
// 为什么用这一串当判据而不是「loop_type 是 resume-template 就重建」：loop_type 只说明这张画布
// 当初选的是哪张预设，之后用户在这上面改名、加节点、删节点全都照样活着。播种不变量不许删用户画布
// （这条裁定写在 memory 与 docs 里），所以只有**一个字节都没动过**的那几张能被安全替换——
// 而节点名字（task_desc）是画布上唯一的人可读身份，改过名字就说明人动过它。
//
// 旧图 9 个节点 / 11 条边（2026-10-21 换形前）：两个「思考」节点各带一份工具白名单，
// 交付靠模型自己调 render_resume + html_to_pdf。
var v19OldResumeTplSignature = []string{
	"start|开始",
	"model|思考（整理简历成稿）",
	"branch|成稿分流",
	"tools|工具（写简历成稿）",
	"model|思考（渲染简历）",
	"tools|工具（渲染简历）",
	"judge|校验交付",
	"branch|交付验收分流",
	"end|结束",
}

// v19OldResumeTplEdgeCount 旧出厂图的边数。与节点多重集一起构成签名：
// 只比节点的话，「删掉一条回环边」那种改动会被当成没动过而整张重建。
const v19OldResumeTplEdgeCount = 11

// v19MidResumeTplSignature 2026-10-21 上午那一版的出厂图（10 节点 / 11 边）：交付那一串是
// 约束生成 → 模板渲染 → 文档转换 三枚。同日用户裁定「合并渲染+转换为一枚节点，简化画布」，
// 于是这一版也成了待替换的旧形状——而 doc-convert 这类节点在换形后**没有执行器**，
// 留在画布上就是「点运行直接报未知节点类型」。它同样只在用户一个字节都没动过时被替换。
var v19MidResumeTplSignature = []string{
	"start|开始",
	"model|思考（整理简历素材）",
	"branch|成稿分流",
	"tools|工具（读素材）",
	"model-constraint|约束生成（合模板 JSON）",
	"template-render|渲染网页简历",
	"doc-convert|转换交付文件",
	"judge|校验交付",
	"branch|交付验收分流",
	"end|结束",
}

// v19MidResumeTplEdgeCount 那一版的边数（11）。
const v19MidResumeTplEdgeCount = 11

// v19OldResumeTplSorted 上面那张表按字典序排好的副本，包初始化时算一次。
// nodeSignature 返回的是排序后的多重集，两边都定序才比得动（Go 的中文按 UTF-8 字节序比，稳定）。
var v19OldResumeTplSorted = func() []string {
	out := append([]string{}, v19OldResumeTplSignature...)
	sort.Strings(out)
	return out
}()

// v19MidResumeTplSorted 同上，第二张旧签名表。
var v19MidResumeTplSorted = func() []string {
	out := append([]string{}, v19MidResumeTplSignature...)
	sort.Strings(out)
	return out
}()

// migrateV19 把**仍是旧出厂形状**的「简历模板助手」画布换成新形状（9 节点 / 10 边，
// 交付那一串改成 模型调用约束 → 渲染并导出 两枚工程侧节点；交付物按姓名分目录）。
//
// 必须排在 ensureSchema **之后**：它读写的 agentloop_graphs / agentloop_nodes / agentloop_edges
// 三张表都由 .sql 声明建出，排在前面会撞「no such table」。
//
// 幂等 + 常态零成本：新图含旧图没有的节点形状（少了 doc-convert 那一枚），
// 替换一次之后签名就不再匹配，二次启动是零操作。库里没有这类画布时一条 UPDATE 都不发。
//
// 每 replacement 一张就记一条日志：这张表动的是**用户资产**，静默替换是这一族最不该有的形状。
func (ds *DataStore) migrateV19() {
	logger := common.LogOf("SqliteDataSource")
	if !ds.hasTable("agentloop_nodes") || !ds.hasTable("agentloop_graphs") {
		return // 全新库：三张表还没被 ensureSchema 建出来，无事可做
	}
	workers, err := ds.resumeTplWorkers()
	if err != nil {
		logger.Errorf("迁移 v19 读取 resume-template 画布失败，本轮不替换: %v", err)
		return
	}
	if len(workers) == 0 {
		return
	}
	// NewSqliteLoopDaos 的返回次序是 (graphs, nodes, edges, runs, nodeRuns)，这里只要中间两个。
	_, nodes, edges, _, _ := loopdao.NewSqliteLoopDaos(ds.db)
	replaced := 0
	for _, wid := range workers {
		mine, err := ds.nodeSignature(wid)
		if err != nil {
			logger.Errorf("迁移 v19 读节点签名失败 worker=%s: %v", wid, err)
			continue
		}
		nEdge, err := ds.edgeCount(wid)
		if err != nil {
			logger.Errorf("迁移 v19 读连线数失败 worker=%s: %v", wid, err)
			continue
		}
	// 两张旧签名任一命中即替换：最旧那一版（模型自己调 render_resume）与 2026-10-21 上午那一版
	// （含 doc-convert，这类节点换形后已没有执行器）。都不命中＝用户动过这张画布，原样留着。
	if !v19Matches(mine, nEdge, v19OldResumeTplSorted, v19OldResumeTplEdgeCount) &&
		!v19Matches(mine, nEdge, v19MidResumeTplSorted, v19MidResumeTplEdgeCount) {
		continue // 用户动过这张画布：原样留着，两枚新节点由他在画布上自己接
	}
	if err := ds.deleteGraph(nodes, edges, wid); err != nil {
			logger.Errorf("迁移 v19 清旧图失败 worker=%s: %v", wid, err)
			continue
		}
		if err := loopdao.SeedTemplateGraph(nodes, edges, wid, loopdao.LoopTypeResumeTpl, ds.workerConfigForLoop(wid)); err != nil {
			logger.Errorf("迁移 v19 重播种失败 worker=%s: %v", wid, err)
			continue
		}
		replaced++
	}
	if replaced > 0 {
		logger.Infof("迁移 v19：%d 张未被改动过的「简历模板助手」画布已换成新形状（成稿 → 约束生成 → 渲染并导出 → 验收）；"+
			"动过的画布原样保留，两枚新节点可在画布上手工接入", replaced)
	}
}

// v19Matches 这张画布是否与某一版旧出厂签名逐条相同（节点多重集 + 边数两条同时命中才算）。
func v19Matches(mine []string, nEdge int, want []string, wantEdge int) bool {
	return strings.Join(mine, "\n") == strings.Join(want, "\n") && nEdge == wantEdge
}

// resumeTplWorkers 列出画布类型是 resume-template 的 worker id（按 id 定序，同一份库两次启动走同一条路）。
func (ds *DataStore) resumeTplWorkers() ([]string, error) {
	rows, err := ds.db.Query("SELECT worker_id FROM agentloop_graphs WHERE loop_type=? ORDER BY worker_id",
		loopdao.LoopTypeResumeTpl)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var wid string
		if err := rows.Scan(&wid); err != nil {
			return nil, err
		}
		out = append(out, wid)
	}
	return out, rows.Err()
}

// nodeSignature 该画布的「类型|节点名」多重集（排序后逐条可比）。
// 只取这两列：pos_x/pos_y 会被自动排版改号，那不算用户动过内容。
func (ds *DataStore) nodeSignature(workerID string) ([]string, error) {
	rows, err := ds.db.Query("SELECT type, task_desc FROM agentloop_nodes WHERE worker_id=? ORDER BY order_no", workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			return nil, err
		}
		out = append(out, typ+"|"+name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// edgeCount 该画布的连线条数（签名的第二半，见 v19OldResumeTplEdgeCount 那条说明）。
func (ds *DataStore) edgeCount(workerID string) (int, error) {
	var n int
	err := ds.db.QueryRow("SELECT COUNT(*) FROM agentloop_edges WHERE worker_id=?", workerID).Scan(&n)
	return n, err
}

// deleteGraph 清掉一张画布的节点与连线。
//
// 走 DAO 而不是裸 SQL DELETE：DAO 那份是这条链上唯一的删除形状（handler 的「重置默认画布 / 切换类型」
// 用的就是它），迁移里另写一套删除就等于养出第二个写者。
// 次序必须**先连线后节点**：边的 from/to 指向节点，先删节点时中途失败会留下一批悬空连线，
// 而悬空连线在画布上是渲染不出、在引擎里是选不出目标的一条静默损坏。
func (ds *DataStore) deleteGraph(nodes loopdao.LoopNodeDao, edges loopdao.LoopEdgeDao, workerID string) error {
	es, err := edges.ListByWorker(workerID)
	if err != nil {
		return err
	}
	for _, e := range es {
		if err := edges.Delete(e.ID); err != nil {
			return err
		}
	}
	ns, err := nodes.ListByWorker(workerID)
	if err != nil {
		return err
	}
	for _, n := range ns {
		if err := nodes.Delete(n.ID); err != nil {
			return err
		}
	}
	return nil
}

// workerConfigForLoop 取 worker 上可继承给节点的那份配置；查不到返回零值（节点自己的提示词照旧）。
//
// 为什么必须真去读这一行而不是传零值：种子里 judge 节点的反思模型默认来自 worker 的 modelConfig，
// 传零值会让判定节点回落到全局默认模型（无 provider/model/apiKey）而鉴权失败——
// 这个坑在 worker 创建路径上踩过一次（见 loop/dao/templates.go 的 WorkerConfig 反思三项注释）。
func (ds *DataStore) workerConfigForLoop(workerID string) loopdao.WorkerConfig {
	var w loopdao.WorkerConfig
	err := ds.db.QueryRow(
		"SELECT role, system_prompt, mode, model_config_json, memory_config_json, config_json, user_memory, client_config "+
			"FROM workers WHERE id=?", workerID).
		Scan(&w.Role, &w.SystemPrompt, &w.Mode, &w.ModelConfig, &w.MemoryConfig, &w.Config, &w.UserMemory, &w.ClientConfig)
	if err != nil {
		// 查不到 worker（外键级联删过画布行残留之类）不是不播种的理由：零值播种照常成立。
		return loopdao.WorkerConfig{}
	}
	// 反思三项默认等于 worker 自身的干活配置（与 handler 的 workerConfigOf 同形，漏一项就会鉴权失败）。
	w.ReflectRole = w.Role
	w.ReflectPrompt = w.SystemPrompt
	w.ReflectModel = w.ModelConfig
	return w
}
