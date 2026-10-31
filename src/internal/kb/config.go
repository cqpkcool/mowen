package kb

import (
	"strings"

	cfg "github.com/mowen/mowen-go/src/internal/config"
)

// Config 知识库域的运行期参数。
//
// 只在这一个结构体里持有，节点与流水线都从它取，不再各自读 ConfigService：
// 于是「哪些参数真的接到了线上」有一条可数的边界，测试可以直接构造它（含零值兜底路径）。
type Config struct {
	// QdrantBaseURL 向量库地址。空串＝整个知识库域关闭（不探测、不建集合）。
	QdrantBaseURL string
	// QdrantAPIKey 仅在走云端实例时需要；本机默认部署留空。
	QdrantAPIKey string
	// Collection 集合名。维度由 Embedder 决定，这里不配 dim——
	// 配了两处就会有一处说谎（EmbeddingGemma 2 恒为 768，没有可填的自由度）。
	Collection string

	MaxTokens      int // 单条文本进模型前的 token 上限，超出截断
	EmbedBatchSize int // 一次 ONNX Run 的条数

	ChunkChars        int     // 切块目标字数
	ChunkOverlapChars int     // 相邻块重叠字数
	DefaultTopK       int     // 节点没配 topK 时的召回条数
	DefaultMinScore   float64 // 节点没配 minScore 时的相似度下限

	MaxFileBytes int64 // 单篇文本文件上限，超过跳过（PDF 扫描件动辄几十 MB）
	// MaxMediaBytes 单个图片/音频/视频文件的上限。
	//
	// 与文本分开两档而不是共用一格：媒体天然比文本大两个数量级（一段 3 分钟的视频 30MB 起），
	// 拿 2MB 去卡它等于这一族永远进不来；反过来把文本抬到 64MB，一次扫描就能读进一本几百 MB 的日志。
	MaxMediaBytes int64
	IncludeExts   []string // 扫描白名单扩展名，小写含点
	IngestTimeout int      // 一次整库入库的墙钟上限（秒）

	// ModelDir EmbeddingGemma 2 模型目录。空＝由 gemma 实现类按 .mowen/models 向上探测。
	ModelDir string
	// ModelFile ONNX 文件名。外部权重那份 .onnx_data 的名字写死在图里，换主文件名不换它。
	ModelFile string

	// WorkspaceRoot 数据根下的工作区（<rootDir>/workspace），是「节点/面板留空时该灌哪个目录」
	// 这条缺省链的兜底，也是默认工作目录的推导基准。
	//
	// 刻意不在 ai.kb.* 里配、也不由 ConfigFrom 从 properties 读：它是数据根派生量，
	// 与配置里那批 ai.kb.* 旋钮不同源，配一份就是给同一件事第二个出处
	// （用户改了 ai.kb.* 改不出工作区，改了工作区又不该动知识库旋钮）。
	// 装配点从 ConfigService.Workspace() 递进来；留空＝这个进程给不出缺省目录，
	// 调用方必须把它当「配置不全」报出去，不能让入库悄悄退回进程 cwd。
	WorkspaceRoot string

	// DataRoot 这份安装的数据根（ConfigService.RootDir()，即那个 .mowen 目录本身）。
	//
	// 目前只有一个用途：推出本机向量库程序的落点 <DataRoot>/qdrant。刻意与 WorkspaceRoot
	// 同一套纪律——数据根派生量，不进 ai.kb.*（同一件事不留第二个出处），也不由 ConfigFrom 读。
	// 留空＝这个进程给不出数据根，面板据此报「找不到本机 Qdrant 程序」并说出它该在哪儿，
	// 而不是去猜进程 cwd 旁边那个 qdrant.exe（猜中过一次，下一次就是在别台机器上起错程序）。
	DataRoot string

	// AutoStart 启动时是否自动拉起本机向量库（配置键 ai.kb.autoStart，出厂为真）。
	//
	// 它判的只是「启动那一次要不要动手」：面板上那枚「启动/停止」按钮、节点检索与入库都不看它，
	// 关掉旋钮不会让知识库变成只读——只是从此启动时不探测、不代起，第一次用到才报「连不上」。
	// 生效范围另有两道闸，见 autostart.go 的 planAutoStart：地址为空（整域关闭）与地址不是本机
	// 都不拉起，第二道是硬约束——本程序只会起 <DataRoot>/qdrant 下那一份本地程序，
	// 配置指向别的机器时去起一个本地进程，等于在用户没提过的机器旁边凭空多一个 6333 监听者。
	AutoStart bool
}

// DefaultConfig 出厂默认值。
//
// 它与 resources/ai-default-specs.properties 里的 ai.kb.* 必须逐项相同，
// 由 config_test.go 的 TestDefaultConfigMatchesFactoryProperties 按默认值量住——两边漂移的症状是「改了配置不生效」，
// 而配置本身没写错，只有把两份默认值摆在一起比才抓得到。
func DefaultConfig() Config {
	return Config{
		QdrantBaseURL:     "http://127.0.0.1:6333",
		QdrantAPIKey:      "",
		Collection:        "mowen_kb",
		MaxTokens:         2048,
		EmbedBatchSize:    8,
		ChunkChars:        600,
		ChunkOverlapChars: 80,
		DefaultTopK:       5,
		DefaultMinScore:   0.7,
		MaxFileBytes:      2097152,
		MaxMediaBytes:     67108864, // 64MB：够放一段 5 分钟的 1080p 或一张高分辨率扫描图
		IncludeExts:       append(defaultTextExts(), MediaExts...),
		IngestTimeout:     600,
		ModelDir:          "",
		ModelFile:         "model_q4.onnx",
		AutoStart:         true,
	}
}

// ConfigFrom 从配置服务读一份配置（config.KBConfig：全机知识库键的读取面）。
//
// 走 getter 而不是直接字符串取键：键名拼错的症状是「读出来永远是默认值」，
// 而 getter 拼错编译不过（与 config 包其余部分同一套防线）。
// 参数故意收成 KBConfig 而不是整个 ConfigService：后者是全仓最广的契约，
// 测试里有一批手写替身，绑上去会让每份夹具都陪葬。
func ConfigFrom(c cfg.KBConfig) Config {
	d := DefaultConfig()
	if c == nil {
		return d
	}
	out := Config{
		QdrantBaseURL:     pickStr(c.KbQdrantBaseUrl(), d.QdrantBaseURL),
		QdrantAPIKey:      strings.TrimSpace(c.KbQdrantApiKey()),
		Collection:        pickStr(c.KbCollection(), d.Collection),
		MaxTokens:         pickInt(c.KbMaxTokens(), d.MaxTokens),
		EmbedBatchSize:    pickInt(c.KbEmbedBatchSize(), d.EmbedBatchSize),
		ChunkChars:        pickInt(c.KbChunkChars(), d.ChunkChars),
		ChunkOverlapChars: pickInt(c.KbChunkOverlapChars(), d.ChunkOverlapChars),
		DefaultTopK:       pickInt(c.KbDefaultTopK(), d.DefaultTopK),
		DefaultMinScore:   pickFloat(c.KbDefaultMinScore(), d.DefaultMinScore),
		MaxFileBytes:      pickLong(c.KbMaxFileBytes(), d.MaxFileBytes),
		MaxMediaBytes:     pickLong(c.KbMaxMediaBytes(), d.MaxMediaBytes),
		IncludeExts:       splitExts(pickStr(c.KbIncludeExts(), joinExts(d.IncludeExts))),
		IngestTimeout:     pickInt(c.KbIngestTimeoutSec(), d.IngestTimeout),
		ModelDir:          strings.TrimSpace(c.KbModelDir()),
		ModelFile:         pickStr(c.KbModelFile(), d.ModelFile),
		// 不过 pickBool：getter 已经把「键缺席 / 留空」折成默认值了（见 aimgmt_kb.go 那句注释），
		// 而 false 本身是一个合法意图（用户显式关掉），再兜一次就等于关掉那一档永远配不出来。
		AutoStart: c.KbAutoStart(),
	}
	return out
}

// pickStr 空串按「未配置」处理回落默认：properties 里留空是「用默认」的写法，
// 而知识库的 URL 一旦落成空串语义就变成「整个域关闭」，两者必须能区分——
// 所以默认值非空的键都走这里。
func pickStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func pickInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func pickFloat(v, def float64) float64 {
	if v <= 0 {
		return def
	}
	return v
}

func pickLong(v, def int64) int64 {
	if v <= 0 {
		return def
	}
	return v
}

// defaultTextExts 白名单里属于文本的那一半（媒体那一半见 media.go 的 MediaExts）。
//
// 两边各写一份字面清单而不是合成一份：入库侧要按「是不是媒体」分两档大小上限
// （见 Config.MaxMediaBytes 与 scan），合一份之后这个判定就得再抄一遍扩展名表。
//
// Excel 五形同批在列（xlsx + xlsm/xlt/xltm/xlam）：ingest 的正文只问 docproc.Default().Read，
// 而那边这四形本来就挂在同一台 xlsx 引擎上（见 spi 那四条常量）。只收 .xlsx 的话，
// 症状是「预览能看、知识库搜不到」，而这两句话在界面上没有任何地方会同时出现。
func defaultTextExts() []string {
	return []string{".md", ".txt", ".pdf", ".docx", ".xlsx", ".xlsm", ".xlt", ".xltm", ".xlam", ".pptx"}
}

func joinExts(exts []string) string { return strings.Join(exts, ",") }

// normExt 把一枚扩展名规整成比对用的形状：小写、含点。不是扩展名的写法（光一个点）返回空串。
//
// 唯一出处：CSV 侧（splitExts）和扫描侧（ingest 的白名单）都必须过它，两边各写一遍就会有
// 一边忘了点前缀——症状是白名单里躺着一枚谁也匹配不上的项，整目录扫到 0 篇还不报错。
func normExt(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, ".") {
		p = "." + p
	}
	// 光一个点（写成 "md, ." 这种）不是扩展名：filepath.Ext 永远返回不了 "."，
	// 留着它等于白名单里躺着一枚谁也匹配不上的项，而真正的清单被用户以为配好了。
	if len(p) < 2 {
		return ""
	}
	return p
}

// splitExts 把 CSV 扩展名清单规整成「小写、含点、去空」的切片。
// 用户写 `md, PDF` 与写 `.md,.pdf` 必须等价：扩展名比的是 filepath.Ext 的返回值（含点、保留大小写）。
func splitExts(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if e := normExt(p); e != "" {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return DefaultConfig().IncludeExts
	}
	return out
}

// effectiveBaseURL 决定「这一次调用打在哪台向量库上」：override 留空＝用全机默认那一份。
//
// 唯一出处。画布节点上那格地址、Service.At 的句柄、以及入库时记进台账 base_url 的值
// 都必须从这里取——两处各写一遍就会出现「台账记的是 A、实际打的是 B」，而那种不一致
// 在检索侧的表现是零召回，谁也看不出是寻址的问题（与 kb.go 上面对「静默零召回」的同一条防线条款）。
func (c Config) effectiveBaseURL(override string) string {
	if o := strings.TrimSpace(override); o != "" {
		return o
	}
	return strings.TrimSpace(c.QdrantBaseURL)
}

// withBaseURL 返回一份只把向量库地址换成 baseURL 的配置副本（其余旋钮原样带着）。
// 值语义：调用方拿到的是一份新结构体，不会把原 Config 改掉。
func (c Config) withBaseURL(baseURL string) Config {
	c.QdrantBaseURL = baseURL
	return c
}

// ingestTimeoutSec 读一次整库入库的墙钟上限（秒），非正值回落出厂默认。
// 换算成 deadline 是调用方的事（ingest.go 拿它配 context.WithTimeout），这里只管这一列的兜底。
func (c Config) ingestTimeoutSec() int {
	if c.IngestTimeout <= 0 {
		d := DefaultConfig()
		return d.IngestTimeout
	}
	return c.IngestTimeout
}
