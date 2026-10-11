package nodes

import (
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 本文件是画布上「知识库检索」那一格的配置层：把 workConfig 里的知识域键翻成一次检索的参数。
//
// 与 compress_config.go 同形状：这张白名单就是「哪些旋钮真的接到了线上」的声明——前端面板只渲染
// 表里的键（跨语言对齐由 web 包的契约测试钉住），代码侧只读表里的键。两边不同批的代价是假旋钮：
// 填了会被接受、看起来生效，实际没人读。

// knowledge 节点 workConfig 的键名。刻意带 kb 前缀的是「域」而不是「节点」：
// topK / minScore 这两个词在别的节点配置里没有第二处使用者，加前缀只会让用户在面板上学第二套词汇。
const (
	kbRootPathKey   = "kbRootPath"
	kbNameKey       = "kbName"
	kbServerUrlKey  = "kbServerUrl"
	kbTopKKey       = "topK"
	kbMinScoreKey   = "minScore"
	kbQueryFromKey  = "queryFrom"
	kbMaxContextKey = "maxContextChars"
)

// knowledgeConfigKeys 知识域节点可配的旋钮清单（顺序即前端渲染顺序）。
var knowledgeConfigKeys = []string{
	kbRootPathKey, kbNameKey, kbServerUrlKey, kbTopKKey, kbMinScoreKey, kbQueryFromKey, kbMaxContextKey,
}

// queryFrom 的两种取值：用户原话 / 上游产出。
const (
	kbQueryFromTask = "task"
	kbQueryFromLast = "last"
)

// kbDefaultContextChars 没配 maxContextChars 时，注入块的字数上限。
//
// 与 ai.kb.* 那 14 项无关，刻意不加配置键：它是「一次检索最多往上下文里塞多少字」的单节点护栏，
// 全局再配一份就多一个出处，而画布上要调的人本来就在这个节点上填。
const kbDefaultContextChars = 4000

// knowledgeConfig 本节点这一次的检索参数。
type knowledgeConfig struct {
	// RootPath 指向本机目录（入库扫描的根）。空＝这一格留了空，由 knowledgeGate 回落成
	// 这个 worker 的工作目录；推不出工作目录时才报死，绝不静默零召回。
	RootPath string
	// Name 台账里这个库的名字，与 workerID 一起决定 BaseID。空＝留空，由 knowledgeGate 回落成
	// 那份目录本身（kb.DefaultBaseName）。为什么不是一把固定的缺省词：BaseID 是台账主键，
	// 固定词会让两张画布各指一个目录却共用同一条台账，第二次入库会先把第一次那批文档
	// 当「磁盘上已消失」剪掉——那是静默抹数据，比配置报错贵得多；按目录命名结构上就没这个机会。
	Name string
	// ServerURL 这一格填的向量库地址（scheme://host:port）。空＝留空，用全机配置那一条
	// （ai.kb.qdrantBaseUrl，出厂就是本机的 http://127.0.0.1:6333）——所以「没填」与
	// 「填了同一个地址」在寻址上完全一致，见 kb.Service.At 那段。
	// 它只改**寻址**：台账、嵌入引擎、本机 qdrant 进程都还是那一份，不因为换台服务器再装配一套。
	ServerURL string
	// TopK / MinScore 传 0 表示「用全局默认」，由 Service.Search 那侧回落（不是这里填默认值）。
	TopK     int
	MinScore float64
	// QueryFrom task=用户原话（出厂默认）/ last=上游产出。
	QueryFrom string
	// MaxContextChars 注入块字数上限（已兜过默认值，恒 >0）。
	MaxContextChars int
}

// knowledgeCfgOf 解析知识域节点的配置。
//
// 非法 queryFrom 不报错、回落 task：那是个下拉框，一个手打的错值把整轮任务判死，
// 代价和收益不成比例（与 compressCfgOf 同一口径）。
func knowledgeCfgOf(n *loopdao.LoopNode) knowledgeConfig {
	c := knowledgeConfig{QueryFrom: kbQueryFromTask, MaxContextChars: kbDefaultContextChars}
	if n == nil {
		return c
	}
	src := n.WorkConfig()
	if src == nil {
		return c
	}
	c.RootPath = strings.TrimSpace(src.Str(kbRootPathKey))
	c.Name = strings.TrimSpace(src.Str(kbNameKey))
	c.ServerURL = strings.TrimSpace(src.Str(kbServerUrlKey))
	if v := src.Int(kbTopKKey); v > 0 {
		c.TopK = v
	}
	if v := src.Float(kbMinScoreKey); v > 0 {
		c.MinScore = v
	}
	switch strings.TrimSpace(src.Str(kbQueryFromKey)) {
	case kbQueryFromLast:
		c.QueryFrom = kbQueryFromLast
	}
	// 空串 / null 都算「没填」：不能把「留空」当成「填了 0」，那会把注入块压成空。
	if v := src.Int(kbMaxContextKey); v > 0 {
		c.MaxContextChars = v
	}
	return c
}
