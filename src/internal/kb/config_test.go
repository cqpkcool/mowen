package kb

import (
	"os"
	"reflect"
	"strings"
	"testing"

	cfg "github.com/mowen/mowen-go/src/internal/config"
)

// 本文件锁「出厂默认值有两份出处」这一族：ai-default-specs.properties 与 DefaultConfig()。
// 两边漂移的症状不是报错，而是「改了配置文件不生效」——配置本身没写错，
// 只有把两份默认值摆在一起量才抓得到（记忆 #89：默认值要有一格按默认值量，闸门别贴上限）。

// TestDefaultConfigMatchesFactoryProperties 走真正的出厂加载器比一遍。
//
// 刻意不用测试自己解析 .properties：那条路径验的是「我的解析器」，不是产品里那份。
func TestDefaultConfigMatchesFactoryProperties(t *testing.T) {
	base := cfg.NewAiManagementConfig(t.TempDir())
	kc, ok := base.(cfg.KBConfig)
	if !ok {
		t.Fatal("出厂配置类不满足 KBConfig：kb.ConfigFrom 拿不到键，知识库十四个参数会永远停在代码字面量上")
	}
	if got := ConfigFrom(kc); !reflect.DeepEqual(got, DefaultConfig()) {
		t.Errorf("出厂配置读出来的 kb.Config 与 DefaultConfig() 分叉：\n出厂=%+v\n代码=%+v", got, DefaultConfig())
	}
}

// TestEveryKbKeyIsUserFileKey ai.kb.* 的每一个键都要登记进 userFileKeys。
//
// 没登记的后果不是读不到，而是「读得到但存不住」：renderUserFile 在用户保存任一设置时会把
// 未登记的键从 config.properties 里抹掉，症状是「手改的配置重启就回到默认值」。
func TestEveryKbKeyIsUserFileKey(t *testing.T) {
	src, err := os.ReadFile("../config/aimgmt.go")
	if err != nil {
		t.Fatalf("读配置实现失败: %v", err)
	}
	text := string(src)
	i := strings.Index(text, "var userFileKeys = []string{")
	if i < 0 {
		t.Fatal("找不到 userFileKeys 声明：那份清单改名了，本围栏要跟着改而不是删掉")
	}
	list := text[i:]
	if j := strings.Index(list, "\n}"); j > 0 {
		list = list[:j]
	}
	for _, key := range []string{
		"ai.kb.qdrantBaseUrl", "ai.kb.qdrantApiKey", "ai.kb.collection",
		"ai.kb.modelDir", "ai.kb.modelFile", "ai.kb.maxTokens", "ai.kb.embedBatchSize",
		"ai.kb.chunkChars", "ai.kb.chunkOverlapChars", "ai.kb.defaultTopK", "ai.kb.defaultMinScore",
		"ai.kb.maxFileBytes", "ai.kb.includeExts", "ai.kb.ingestTimeoutSec",
	} {
		if !strings.Contains(list, `"`+key+`"`) {
			t.Errorf("键 %s 没登记进 userFileKeys：用户手改的那一行会在下一次保存设置时被抹掉", key)
		}
	}
	if n := strings.Count(list, `"ai.kb.`); n < 14 {
		t.Errorf("userFileKeys 里只认出 %d 个 ai.kb.* 键，少于本测试点名的 14 个 —— 清单被截断了", n)
	}
}

// fakeKB 是 KBConfig 的替身：每个字段都是「配置服务会返回什么」，
// 零值表示留空/未配置，用来量回落分支。
type fakeKB struct {
	str    map[string]string
	ints   map[string]int
	floats map[string]float64
	longs  map[string]int64
}

func (f *fakeKB) s(k string) string { return f.str[k] }
func (f *fakeKB) i(k string) int    { return f.ints[k] }
func (f *fakeKB) fl(k string) float64 {
	if f.floats == nil {
		return 0
	}
	return f.floats[k]
}
func (f *fakeKB) lo(k string) int64 {
	if f.longs == nil {
		return 0
	}
	return f.longs[k]
}

func (f *fakeKB) KbQdrantBaseUrl() string    { return f.s("qdrantBaseUrl") }
func (f *fakeKB) KbQdrantApiKey() string     { return f.s("qdrantApiKey") }
func (f *fakeKB) KbCollection() string       { return f.s("collection") }
func (f *fakeKB) KbModelDir() string         { return f.s("modelDir") }
func (f *fakeKB) KbModelFile() string        { return f.s("modelFile") }
func (f *fakeKB) KbMaxTokens() int           { return f.i("maxTokens") }
func (f *fakeKB) KbEmbedBatchSize() int      { return f.i("embedBatchSize") }
func (f *fakeKB) KbChunkChars() int          { return f.i("chunkChars") }
func (f *fakeKB) KbChunkOverlapChars() int   { return f.i("chunkOverlapChars") }
func (f *fakeKB) KbDefaultTopK() int         { return f.i("defaultTopK") }
func (f *fakeKB) KbDefaultMinScore() float64 { return f.fl("defaultMinScore") }
func (f *fakeKB) KbMaxFileBytes() int64      { return f.lo("maxFileBytes") }
func (f *fakeKB) KbMaxMediaBytes() int64     { return f.lo("maxMediaBytes") }
func (f *fakeKB) KbIncludeExts() string      { return f.s("includeExts") }
func (f *fakeKB) KbIngestTimeoutSec() int    { return f.i("ingestTimeoutSec") }

// TestConfigFromNilKeepsDefaults 传 nil（配置服务缺失）必须原样落到出厂默认而不是零值。
//
// 零值 Config 的 QdrantBaseURL 是空串＝整个知识库域关闭，那会让「装配失败」退化成静默禁用。
func TestConfigFromNilKeepsDefaults(t *testing.T) {
	if got := ConfigFrom(nil); !reflect.DeepEqual(got, DefaultConfig()) {
		t.Errorf("nil 配置没落到默认值：%+v", got)
	}
}

func TestConfigFromOverridesAndFallbacks(t *testing.T) {
	d := DefaultConfig()
	f := &fakeKB{
		str: map[string]string{
			"qdrantBaseUrl": "  http://127.0.0.1:7333 ",
			"qdrantApiKey":  "  secret  ",
			"collection":    "", // 留空＝用默认
			"modelDir":      "", // 留空＝向上探测，这一列的默认本来就是空串
			"modelFile":     "m.onnx",
			"includeExts":   "md, PDF,.DOCX,",
		},
		ints: map[string]int{
			"maxTokens":        0, // <=0 一律回落默认
			"chunkChars":       -5,
			"defaultTopK":      3,
			"embedBatchSize":   2,
			"ingestTimeoutSec": 0,
		},
		floats: map[string]float64{"defaultMinScore": 0},
		longs:  map[string]int64{"maxFileBytes": 4096},
	}
	got := ConfigFrom(f)

	if got.QdrantBaseURL != "http://127.0.0.1:7333" {
		t.Errorf("地址没去空白或没生效：%q", got.QdrantBaseURL)
	}
	if got.QdrantAPIKey != "secret" {
		t.Errorf("令牌没去空白：%q（带着空格发出去就是 401，且报错看不出为什么）", got.QdrantAPIKey)
	}
	if got.Collection != d.Collection {
		t.Errorf("留空没回落默认集合：%q", got.Collection)
	}
	if got.ModelDir != "" {
		t.Errorf("模型目录留空应当保持空串（空＝向上探测），实得 %q", got.ModelDir)
	}
	if got.ModelFile != "m.onnx" {
		t.Errorf("模型文件名没生效：%q", got.ModelFile)
	}
	if got.MaxTokens != d.MaxTokens || got.ChunkChars != d.ChunkChars || got.IngestTimeout != d.IngestTimeout {
		t.Errorf("<=0 的整数没回落默认：%+v", got)
	}
	if got.DefaultTopK != 3 || got.EmbedBatchSize != 2 || got.MaxFileBytes != 4096 {
		t.Errorf("显式配置没透传：%+v", got)
	}
	if got.DefaultMinScore != d.DefaultMinScore {
		t.Errorf("minScore=0 应当回落默认 0.7（0 在检索里等于「什么都召回」），实得 %v", got.DefaultMinScore)
	}
	want := []string{".md", ".pdf", ".docx"}
	if !reflect.DeepEqual(got.IncludeExts, want) {
		t.Errorf("扩展名白名单没规整成「小写含点去空」：%q，期望 %q", got.IncludeExts, want)
	}

	// 纯空白的字符串项同样按「未配置」处理：留空白的地址在 NewStore 眼里是非空，
	// 会真的发一次探测请求，症状从「没配＝整域关闭」变成「连不上一个说不清的东西」。
	blank := &fakeKB{str: map[string]string{"qdrantBaseUrl": "   ", "collection": " \t ", "modelFile": " "}}
	if got := ConfigFrom(blank); got.QdrantBaseURL != d.QdrantBaseURL ||
		got.Collection != d.Collection || got.ModelFile != d.ModelFile {
		t.Errorf("纯空白配置没回落默认：url=%q collection=%q modelFile=%q",
			got.QdrantBaseURL, got.Collection, got.ModelFile)
	}
}

func TestSplitExtsNeverEndsUpEmpty(t *testing.T) {
	// 全空白的一项不能让白名单变成空集：空集＝一篇都不扫，症状是「库建好了但 0 篇」。
	for _, s := range []string{"", " , , ", ".,"} {
		if got := splitExts(s); len(got) == 0 {
			t.Errorf("splitExts(%q) 返回空清单：入库会一篇都不扫", s)
		} else if !reflect.DeepEqual(got, DefaultConfig().IncludeExts) {
			t.Errorf("splitExts(%q) = %q，期望回落出厂默认清单", s, got)
		}
	}
}

// TestIngestTimeoutSecFallback 零值配置（直接构造的 Config）也必须给得出一个真上限。
//
// 0 秒的 context 超时＝Ingest 一进去就取消，表现为「点了入库，什么都没发生」。
func TestIngestTimeoutSecFallback(t *testing.T) {
	if got := (Config{}).ingestTimeoutSec(); got != DefaultConfig().IngestTimeout {
		t.Errorf("零值 Config 的入库超时 = %d，期望默认 %d", got, DefaultConfig().IngestTimeout)
	}
	if got := (Config{IngestTimeout: 45}).ingestTimeoutSec(); got != 45 {
		t.Errorf("显式 45 秒没透传：%d", got)
	}
}
