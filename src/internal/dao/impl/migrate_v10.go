package impl

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// v10 就地迁移：摘掉存量画布上的独立「上下文压缩」节点，把它的压缩参数搬到下游模型节点。
//
// 为什么必须动数据而不是只改模板：播种是幂等跳过（同一个 worker 已有画布就不再种），
// 所以 templates.go 里删掉 newCompactNode 对**任何一张存量画布都不生效**——用户打开画布
// 仍会看到那个节点，而它在引擎里已经没有执行器：跑到那一格直接报「未知节点类型」，整轮以 error 收尾。
// 换句话说，不改数据就是把「一升级就跑不了」留在用户机器上。
//
// 三条口径（2026-09-24 用户裁定的保守版）：
//  1. 摘节点 + 接边：把「进入压缩节点」的那条边接到它唯一的下游。形状不是单入单出时仍然摘、
//     也仍然按 入×出 接上（否则下游变成没有入边的孤儿节点，见 reconnect），但不带参、逐条写进日志。
//  2. 参数归模型节点，且**不覆盖**：下游模型节点已有的同名键保持原值。压缩参数在模型节点上
//     是「本节点自己填的口径」，替它改成上游遗留值等于覆盖用户显式配置。
//  3. 键名换一次：旧节点的模式键叫 mode，模型节点的 workConfig 里 mode 另有含义（工作模式一类
//     的共享包），入口读的是 compressMode（见 loop/nodes/compress_config.go）。
//
// 幂等：第二遍启动查不到 type='compact' 的节点，整段直接返回。
func (ds *DataStore) migrateV10() {
	log := common.LogOf("SqliteDataSource")
	if !ds.hasTable("agentloop_nodes") {
		return
	}
	type legacy struct {
		id, workerID, cfg string
	}
	var legacyNodes []legacy
	rows, err := ds.db.Query(`SELECT id, worker_id, work_config_json FROM agentloop_nodes WHERE type=? ORDER BY worker_id, id`,
		loopdao.LoopNodeCompact)
	if err != nil {
		log.Errorf("迁移 v10 读取压缩节点失败: %v", err)
		return
	}
	for rows.Next() {
		var l legacy
		if e := rows.Scan(&l.id, &l.workerID, &l.cfg); e != nil {
			_ = rows.Close()
			log.Errorf("迁移 v10 扫描压缩节点失败: %v", e)
			return
		}
		legacyNodes = append(legacyNodes, l)
	}
	_ = rows.Close()
	if len(legacyNodes) == 0 {
		return
	}

	moved, skipped := 0, 0
	for _, l := range legacyNodes {
		ins, outs, e := incidentEdges(ds.db, l.id)
		if e != nil {
			log.Errorf("迁移 v10 读节点 %s 的连线失败: %v", l.id, e)
			continue
		}
		// 只有干净的「一进一出、且出的那一头是模型节点」才带参接管：压缩参数只对紧接着的
		// 那一次模型调用有意义，形状一歪就说明这张图已经不是出厂那段线性回喂，猜一个下游
		// 等于把参数塞进不相关的节点。
		takeover := ""
		if len(ins) == 1 && len(outs) == 1 {
			if t, ok := nodeTypeOf(ds.db, outs[0].to); ok && t == loopdao.LoopNodeModel {
				takeover = outs[0].to
			}
		}
		if takeover == "" {
			skipped++
			log.Warnf("迁移 v10：压缩节点 %s（worker %s）没有可带参接管的单入单出模型下游（入 %d 出 %d），已摘除并重新接线，但压缩参数没有并入任何节点，请检查该处配置",
				l.id, l.workerID, len(ins), len(outs))
		} else if mergeCompressCfg(ds.db, takeover, l.cfg) {
			moved++
		}
		if e := reconnect(ds.db, l.workerID, l.id, ins, outs); e != nil {
			log.Errorf("迁移 v10 接管 %s 的连线失败: %v", l.id, e)
			continue // 接不上就别删节点：留下可诊断的现场，比留下一张断开的图好
		}
		if e := retargetRules(ds.db, l.workerID, l.id, takeover); e != nil {
			log.Warnf("迁移 v10：节点 %s 的分流规则改指失败: %v", l.id, e)
		}
		if _, e := ds.db.Exec(`DELETE FROM agentloop_nodes WHERE id=?`, l.id); e != nil {
			log.Errorf("迁移 v10 删除压缩节点 %s 失败: %v", l.id, e)
			continue
		}
	}
	log.Infof("迁移 v10：已摘除 %d 个独立压缩节点（%d 个的压缩参数并入了下游模型节点，%d 个因形状不规则或下游不是模型节点而未带参）",
		len(legacyNodes), moved, skipped)
}

// edgeEnd 连线的一端：接管只用得上 from 或 to 之一，和这条边的求值顺序 seq。
type edgeEnd struct {
	from string
	to   string
	seq  int
}

// incidentEdges 读出进入 / 离开某个节点的全部连线（按 seq 升序，接管时保持原有求值顺序）。
func incidentEdges(db *sql.DB, nodeID string) (ins, outs []edgeEnd, err error) {
	collect := func(q string) ([]edgeEnd, error) {
		rs, e := db.Query(q, nodeID)
		if e != nil {
			return nil, e
		}
		defer rs.Close()
		var out []edgeEnd
		for rs.Next() {
			var ed edgeEnd
			if e := rs.Scan(&ed.from, &ed.to, &ed.seq); e != nil {
				return nil, e
			}
			out = append(out, ed)
		}
		return out, rs.Err()
	}
	if ins, err = collect(`SELECT from_node, to_node, seq FROM agentloop_edges WHERE to_node=? ORDER BY seq, id`); err != nil {
		return
	}
	outs, err = collect(`SELECT from_node, to_node, seq FROM agentloop_edges WHERE from_node=? ORDER BY seq, id`)
	return
}

// nodeTypeOf 取节点类型；节点不存在时 ok=false（存量脏数据里连线指向过已删节点）。
func nodeTypeOf(db *sql.DB, id string) (string, bool) {
	var t string
	e := db.QueryRow(`SELECT type FROM agentloop_nodes WHERE id=?`, id).Scan(&t)
	if e != nil {
		return "", false
	}
	return t, true
}

// compressParamKeys 旧压缩节点上真正接线到压缩入口的那几个键（顺序固定，只为日志可读）。
//
// 键名与 loop/nodes/compress_config.go 的 compactOverrideKeys 一字不差：那份名单是
// 「哪些参数接到了线上」的声明，这里多写一个就会把旧节点上没接线的残留键搬进模型节点，
// 让下一个用户以为它有效。两表的对齐由 web 包的契约测试钉住。
var compressParamKeys = []string{
	"contextTokenBudget", "contextCharBudget", "contextCompactTriggerPercent",
	"contextHeadProtect", "contextTailRatio", "contextToolResultMaxChars",
}


// mergeCompressCfg 把旧压缩节点的参数并进下游模型节点的 workConfig，返回是否真的写了键。
//
// 不覆盖是硬口径：模型节点已有的同名键一律保留原值。留空 / 非法 JSON 一律不动（空串按「一个键都没有」
// 处理，非法 JSON 则宁可不搬——覆盖它等于替用户丢掉一份手改过的配置）。
func mergeCompressCfg(db *sql.DB, modelID, legacyCfg string) bool {
	src := jsonx.ParseObject(strings.TrimSpace(legacyCfg))
	if src == nil {
		src = jsonx.NewObject()
	}
	raw := ""
	if e := db.QueryRow(`SELECT work_config_json FROM agentloop_nodes WHERE id=?`, modelID).Scan(&raw); e != nil {
		return false
	}
	if !json.Valid([]byte(raw)) {
		return false // 非法 JSON：不猜内容，也不覆盖
	}
	dst := jsonx.ParseObject(raw)
	if dst == nil {
		dst = jsonx.NewObject()
	}
	wrote := 0
	// 模式键换名：mode → compressMode（同名两个含义是必然踩的坑）。
	if m := strings.TrimSpace(dst.Str("compressMode")); m == "" {
		if v := strings.TrimSpace(src.Str("mode")); v != "" {
			dst.Put("compressMode", v)
			wrote++
		}
	}
	for _, k := range compressParamKeys {
		v := src.Get(k)
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue // 留空 = 继承全局，不是一次覆盖
		}
		if dst.Has(k) {
			continue // 模型节点自己填过：不替它改
		}
		dst.Put(k, v)
		wrote++
	}
	if wrote == 0 {
		return false
	}
	_, e := db.Exec(`UPDATE agentloop_nodes SET work_config_json=? WHERE id=?`, dst.JSON(), modelID)
	return e == nil
}

// reconnect 让压缩节点的上下游直接相接，随后删掉它自己的连线（删节点时级联，这里显式删以免中途撞唯一约束）。
//
// 入/出各一条 → 精确接管，且沿用「进入边」原有的 seq：同一起点多条出边的求值顺序由 seq 决定
// （见 routeNextNode），换掉 seq 会改画布的走法。形状不规则时按 入×出 全连接——这是「路过一站」
// 这件事在图上唯一不丢信息的写法，宁可多一条边也不能让下游变成没有入边的孤儿节点
// （ValidateForRun 会判非法，引擎随即整张画布删掉重建，用户的图就没了）。
func reconnect(db *sql.DB, workerID, nodeID string, ins, outs []edgeEnd) error {
	now := time.Now().UnixMilli()
	for _, in := range ins {
		for _, out := range outs {
			if in.from == out.to {
				continue // 自环不是「路过」，留给用户自己画
			}
			var dup int
			if e := db.QueryRow(`SELECT COUNT(1) FROM agentloop_edges WHERE from_node=? AND to_node=?`,
				in.from, out.to).Scan(&dup); e == nil && dup > 0 {
				continue // 已经直连过了（图上本来就有旁路）
			}
			if _, e := db.Exec(`INSERT INTO agentloop_edges(id,worker_id,from_node,to_node,seq,created_at) VALUES(?,?,?,?,?,?)`,
				common.IDOf("le"), workerID, in.from, out.to, in.seq, now); e != nil {
				return e
			}
		}
	}
	if _, e := db.Exec(`DELETE FROM agentloop_edges WHERE from_node=? OR to_node=?`, nodeID, nodeID); e != nil {
		return e
	}
	return nil
}

// retargetRules 把别处指向压缩节点的分流规则目标改成它的下游（接管者）。
//
// 为什么必须跟着改：规则目标是一个节点 ID，节点没了之后 filterBranchEdges 找不到目标节点，
// 那条边就永远不命中——用户的「判负回炉」会静默变成走 default。改不动（没有唯一下游）时保持原样，
// 由日志透出。按 JSON 结构逐条比对而不是整串替换 ID：ID 出现在哪个字段要有确定答案。
func retargetRules(db *sql.DB, workerID, oldID, newID string) error {
	if newID == "" {
		return nil
	}
	rows, err := db.Query(`SELECT id, branch_cond_json FROM agentloop_nodes WHERE worker_id=? AND branch_cond_json<>''`, workerID)
	if err != nil {
		return err
	}
	type patch struct{ id, json string }
	var patches []patch
	for rows.Next() {
		var id, raw string
		if e := rows.Scan(&id, &raw); e != nil {
			_ = rows.Close()
			return e
		}
		if !strings.Contains(raw, oldID) {
			continue
		}
		var cond map[string]any
		if e := json.Unmarshal([]byte(raw), &cond); e != nil {
			continue // 非法 JSON 不猜，原样留着
		}
		changed := false
		if v, ok := cond["default"].(string); ok && v == oldID {
			cond["default"] = newID
			changed = true
		}
		if rules, ok := cond["rules"].([]any); ok {
			for _, r := range rules {
				m, ok := r.(map[string]any)
				if !ok {
					continue
				}
				if v, ok := m["to"].(string); ok && v == oldID {
					m["to"] = newID
					changed = true
				}
			}
		}
		if !changed {
			continue
		}
		b, e := json.Marshal(cond)
		if e != nil {
			continue
		}
		patches = append(patches, patch{id, string(b)})
	}
	_ = rows.Close()
	if e := rows.Err(); e != nil {
		return e
	}
	for _, p := range patches {
		if _, e := db.Exec(`UPDATE agentloop_nodes SET branch_cond_json=? WHERE id=?`, p.json, p.id); e != nil {
			return e
		}
	}
	return nil
}
