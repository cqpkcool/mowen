// Package tplsession 给「上传一份文档 → 整理成 HTML 模板」那条**不走画布**的 agent 循环
// 留一份过程档案：`<数据根>/work/tempagentloop/<会话名>-<id>/session.json`。
//
// 为什么要有这一层（2026-10-27 用户裁定）：那条循环既没有画布那三行库记录（worker/task/run），
// 也就不进 round_traces、不进 agentloop_node_runs ⇒ 一旦「整理失败」，用户手里只有一行回包文案，
// 盘上没有任何东西能回答「它到底问了模型几次、每一轮交了什么、哪一处不合格」。
// 这一层补的就是那份档案：**成功即删**（那一趟成了，落盘的模板就是产出，不需要第二份记录），
// **失败保留**（错误文案只有一行，档案里有逐轮），超龄由 common.SweepAgentLoopTemp 在下次启动收掉。
//
// 三条承重口径，改这一层前先读：
//  1. 本包是这条循环**唯一**的落盘者。tplimport 那边一个字节都不写（它的口径 3），递过去的
//     是一个只上报的接口（tplimport.SessionSink）——「跑循环」与「记账」分在两层，单测各测各的。
//  2. 正文一律**截断后**进档案，二进制不进 JSON。session.json 是给人读的：一份 430KB 的底稿
//     抄进去会变成近一倍的转义串，而它作为文件本来就躺在同一棵目录里（draft.html），
//     JSON 只记 相对路径 + 字节数 + sha1。截断必须被如实标出来（Truncated），
//     不能让人以为档案里那就是全文。
//  3. 这一棵目录在文件工具沙箱的第 2 圈（work）里面 ⇒ 开了工具之后，模型读文件的工具
//     **读得到这一趟上传的文档正文与档案**。这是刻意接受的代价（给会话目录单开一圈，
//     对工具没有任何保护意义，只是把它藏起来）；密钥与业务库在圈外，见 common/rootlayout.go
//     那条 TestWorkCircleExcludesDatabaseAndUserConfig。
package tplsession

// 档案的生命周期取值域：只有这两种会落到盘上（running 只出现在中途 flush 的那几版里）。
const (
	// StatusOK 这一趟走到了落盘，目录随即被删（成功即删）。
	StatusOK = "ok"
	// StatusFailed 这一趟死在中途，档案整棵留在盘上待排查、待清扫。
	StatusFailed = "failed"
	// StatusRunning 还在跑：每次 flush 都带这个值，Close 时才换成终态。
	// 看见一枚 StatusRunning 的档案就知道上一次是**被外力打断**的（进程没了、没走到 Close）。
	StatusRunning = "running"
)

// MaxFieldChars 档案里单段正文的上限（按**字**裁，不是字节）。
//
// 取 4000 个字的理由：工具参数与不合格清单是最容易顶满的两段，而一份模板正文动辄几十万字节
// （它同时作为 draft.html 躺在同一棵目录里，档案里那一份只是索引）。留 4000 字够看清
// 「模型这一轮到底交了个什么形状」，再多就是拿 JSON 当第二份原文。
const MaxFieldChars = 4000

// Record 一趟会话的档案本体，session.json 的顶层形状。
//
// ⚠ 这里的 json 标签名在 docs/tplsession-conversation-archive-layer.md 第 3 节逐字段抄了一份（那份就是本层的实现文档），
// 改名要同步它；档案只由本包写，没有第二个读者会依赖它的兼容。
type Record struct {
	// ID 会话 id（common.IDOf("als")，时间有序）。目录名与档案都用它，两者不会各排一次。
	ID string `json:"id"`
	// Name 用户在上传弹窗里填的那一格（净化后）；没填时是上传文档的文件名主干。
	Name string `json:"name"`
	// Scratch 会话目录的绝对路径。失败的回执里念的就是这一串——不写出来没人知道去哪看。
	Scratch string `json:"scratch"`
	// StartedAt / EndedAt 这一趟的起止。EndedAt 只由 Close 写；档案里它为空而 Status 已是终态，
	// 说明 flush 与 Close 之间进程被打断了。
	StartedAt string `json:"startedAt"`
	EndedAt   string `json:"endedAt,omitempty"`
	// Status 见上面那三枚取值域。
	Status string `json:"status"`
	// Model 这一趟用的模型名（照抄回包，便于「换个模型再传一次」时对着比）。
	Model string `json:"model,omitempty"`
	// Spec 那份「怎么写」的说明书快照。整份进系统提示词，所以值得留一档：
	// 用户后来改了那一格，档案里那一份才是当时真正的输入。
	Spec string `json:"spec,omitempty"`
	// Tools 这一趟**允许真去调用**的工具名（空＝没开工具那一维）。
	Tools []string `json:"tools,omitempty"`
	// Limits 两个轮数上限，与当时那趟真正生效的值同批写入（不是配置缺省的转抄）。
	Limits Limits `json:"limits"`
	// Rounds 逐轮往来，按发生次序。
	Rounds []Round `json:"rounds,omitempty"`
	// Files 档案引用的文件（底稿、候选清单、页面图），只记指针与指纹，不记内容。
	Files []File `json:"files,omitempty"`
	// Error 这一趟为什么死：handler 报给用户那一句的同一份文案，两边不许各写一套。
	Error string `json:"error,omitempty"`
}

// Limits 这条循环的两个轮数上限。
type Limits struct {
	// MaxRepair 「整理」那一趟首轮之外的重问次数（tplimport 侧的同一枚数）。
	MaxRepair int `json:"maxRepair"`
	// MaxToolRounds 一轮之内允许真调用工具的最大次数；0＝这一趟没有开工具。
	MaxToolRounds int `json:"maxToolRounds"`
}

// Round 一轮模型往来。
type Round struct {
	// Index 第几轮，从 0 起。
	Index int `json:"index"`
	// Phase 这一轮属于哪一步：convert（文档→HTML）/ rename（起字段名）/ import（整理成模板）。
	Phase string `json:"phase"`
	// Role 这一条是模型交的（assistant）还是回灌给它的（tool）。一轮通常成对出现。
	Role string `json:"role"`
	// Name 工具名；Role 为 assistant 且这一轮没调工具时为空。
	Name string `json:"name,omitempty"`
	// Text 正文（Role=assistant）、工具参数原文（Role=assistant 且调了工具）、
	// 或工具结果/回灌的那句话（Role=tool）。三者按 Role+Name 区分，不各开一个字段：
	// 档案要回答的是「这一轮模型看见了什么、吐了什么」，分三格会把一条往来拆散。
	Text string `json:"text,omitempty"`
	// Truncated Text 被 MaxFieldChars 裁过。
	Truncated bool `json:"truncated,omitempty"`
	// Usage 这一轮响应带回的 token 读数（Role=tool 的那半条没有响应，全零）。
	Usage Usage `json:"usage"`
}

// Usage 一轮的 token 读数。
//
// 这条循环是全仓唯一**不写库**的模型调用（没有 node_runs、没有 round_traces），
// 所以这三个数不进档案就永久丢失——它是这一层存在的理由之一。
type Usage struct {
	// Prompt 输入 token。
	Prompt int `json:"prompt"`
	// Completion 输出 token。
	Completion int `json:"completion"`
	// Total 总数；服务端没回 total 时由本包补成 prompt+completion。
	Total int `json:"total"`
}

// File 档案引用的一个文件。
type File struct {
	// Kind 这一枚是干什么的：draft（转出来的 HTML 底稿）/ cands（候选清单）/ page（PDF 页面图）。
	Kind string `json:"kind"`
	// Path 相对会话目录的路径（档案与文件同一棵目录，绝对路径没有额外信息）。
	Path string `json:"path"`
	// Bytes 字节数。
	Bytes int64 `json:"bytes"`
	// SHA1 内容指纹。留它是为了「档案说存了这份、盘上那份还是不是那份」这件事可判——
	// 失败现场被人手工动过，只比字节数看不出来。
	SHA1 string `json:"sha1"`
}
