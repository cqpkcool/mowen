package kb

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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
		t.Fatal("出厂配置类不满足 KBConfig：kb.ConfigFrom 拿不到键，知识库那批机器级参数会永远停在代码字面量上")
	}
	if got := ConfigFrom(kc); !reflect.DeepEqual(got, DefaultConfig()) {
		t.Errorf("出厂配置读出来的 kb.Config 与 DefaultConfig() 分叉：\n出厂=%+v\n代码=%+v", got, DefaultConfig())
	}
}

// kbUserFileKeys 知识域那批机器级键的账目本身：getter、出厂默认行、userFileKeys 清单三处都跟它对。
// 加一枚旋钮只改这一处，三处各配一条红。
func kbUserFileKeys() []string {
	return []string{
		"ai.kb.qdrantBaseUrl", "ai.kb.qdrantApiKey", "ai.kb.collection",
		"ai.kb.modelDir", "ai.kb.modelFile", "ai.kb.maxTokens", "ai.kb.embedBatchSize",
		"ai.kb.chunkChars", "ai.kb.chunkOverlapChars", "ai.kb.defaultTopK", "ai.kb.defaultMinScore",
		"ai.kb.maxFileBytes", "ai.kb.maxMediaBytes", "ai.kb.includeExts", "ai.kb.ingestTimeoutSec",
		"ai.kb.autoStart",
	}
}

func readFileForFence(t *testing.T, rel string) string {
	t.Helper()
	src, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("读 %s 失败: %v", rel, err)
	}
	return string(src)
}

// TestEveryKbKeyIsUserFileKey ai.kb.* 的每一个键都要登记进 userFileKeys。
//
// 没登记的后果不是读不到，而是「读得到但存不住」：renderUserFile 在用户保存任一设置时会把
// 未登记的键从 config.properties 里抹掉，症状是「手改的配置重启就回到默认值」。
func TestEveryKbKeyIsUserFileKey(t *testing.T) {
	text := readFileForFence(t, "../config/aimgmt.go")
	i := strings.Index(text, "var userFileKeys = []string{")
	if i < 0 {
		t.Fatal("找不到 userFileKeys 声明：那份清单改名了，本围栏要跟着改而不是删掉")
	}
	list := text[i:]
	if j := strings.Index(list, "\n}"); j > 0 {
		list = list[:j]
	}
	// 这份逐枚清单是「知识域有哪些机器级旋钮」的账目本身，正反两个方向都跟它对：
	// 正向漏一枚＝那枚旋钮存不住；反向多一枚＝有人加了键却没记账（getter、默认值两处没人管）。
	kbKeys := kbUserFileKeys()
	quoted := make(map[string]bool, len(kbKeys))
	for _, k := range kbKeys {
		quoted[`"`+k+`"`] = true
		if !strings.Contains(list, `"`+k+`"`) {
			t.Errorf("键 %s 没登记进 userFileKeys：用户手改的那一行会在下一次保存设置时被抹掉", k)
		}
	}
	if n := strings.Count(list, `"ai.kb.`); n < len(kbKeys) {
		t.Errorf("userFileKeys 里只认出 %d 个 ai.kb.* 键，少于本测试点名的 %d 个 —— 清单被截断了", n, len(kbKeys))
	}
	for _, m := range regexp.MustCompile(`"ai\.kb\.[A-Za-z]+"`).FindAllStringSubmatch(list, -1) {
		if !quoted[m[0]] {
			t.Errorf("%s 登记进了 userFileKeys 却没被本测试点名：清单与判据分叉了，新增的键没人管它有没有 getter 与默认值", m[0])
		}
	}
}

// TestEveryKbKeyHasGetterAndFactoryDefault 一枚机器级旋钮必须同时有 getter 与出厂默认行。
//
// 三处各写一遍是这一族的既有形状（properties 的默认值 ⇔ getter ⇔ userFileKeys 清单），
// 少任何一处的症状都不是报错：
//   - 只进清单、没有 getter → 用户改得动、程序读不到，「改了不生效」；
//   - 只有 getter、properties 没那行 → defaultOf 给空串，布尔那类会读成 false，
//     于是「出厂默认」这件事在两份文件里不是同一个值（本测试把两半都量上）。
func TestEveryKbKeyHasGetterAndFactoryDefault(t *testing.T) {
	getterSrc := readFileForFence(t, "../config/aimgmt_kb.go")
	specs := readFileForFence(t, "../config/resources/ai-default-specs.properties")
	lines := map[string]bool{}
	for _, ln := range strings.Split(specs, "\n") {
		if v := strings.TrimRight(ln, "\r"); strings.Contains(v, "=") && !strings.HasPrefix(strings.TrimSpace(v), "#") {
			lines[strings.TrimSpace(strings.SplitN(v, "=", 2)[0])] = true
		}
	}
	for _, key := range kbUserFileKeys() {
		if !strings.Contains(getterSrc, `"`+key+`"`) {
			t.Errorf("%s 没有对应的 getter：它登记进了用户文件清单，程序却一个字都读不到（改了不生效）", key)
		}
		if !lines[key] {
			t.Errorf("%s 在 ai-default-specs.properties 里没有出厂默认行：defaultOf 给空串，布尔那类会读成 false", key)
		}
	}
}

// TestAutoStartFactoryDefaultIsOn 这一枚旋钮的默认必须是「开」，而且要由真正的出厂加载器量出来。
//
// 上面那条 DeepEqual 结构上已经含它（两边都是整份 Config），但那份红了只会说「两边分叉」，
// 说不出该往哪边修。这一枚值得单独点名：默认从开变关的症状是「启动不再拉起向量库」，
// 而没人会怀疑到自己没配的那一行上。
func TestAutoStartFactoryDefaultIsOn(t *testing.T) {
	base := cfg.NewAiManagementConfig(t.TempDir())
	kc, ok := base.(cfg.KBConfig)
	if !ok {
		t.Fatal("出厂配置类不满足 KBConfig")
	}
	if !kc.KbAutoStart() {
		t.Error("出厂读出的 ai.kb.autoStart = false，期望 true（默认开：装上就该能用）")
	}
	if !DefaultConfig().AutoStart {
		t.Error("DefaultConfig().AutoStart = false，与出厂 properties 分叉")
	}
}

// TestAutoStartReadsWhatTheUserFileSays 「关掉那一档」必须在**真加载器**上量到，不能在替身上量。
//
// 上面两条各量一头：出厂默认那一条量「没写的时候是开」，ConfigFrom 那一条量「原样透传」。
// 两头都放行同一种坏法：getter 写成 `return true`，或者键名少抄一个字母——出厂那一眼照样 true、
// 替身照样给 false，全绿；而用户在 config.properties 里逐字写下 false 却一字都不生效，
// 症状是「文件里明明写着 false，界面上那一格却说开」，而这枚旋钮唯一的用途就是被写成 false。
//
// 最后那一发顺带量「文件还在不在」：renderUserFile 会把没登记进 userFileKeys 的键整个抹掉，
// 那种漏登记的形状在读取侧完全看不出来（读的那一次是对的，用户下一次保存任何设置时才把行抹掉）。
func TestAutoStartReadsWhatTheUserFileSays(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.properties")
	if err := os.WriteFile(file, []byte("ai.kb.autoStart=false\n"), 0o644); err != nil {
		t.Fatalf("写用户文件失败：%v", err)
	}
	kc, ok := cfg.NewAiManagementConfig(dir).(cfg.KBConfig)
	if !ok {
		t.Fatal("出厂配置类不满足 KBConfig")
	}
	if kc.KbAutoStart() {
		t.Error("用户文件里写着 false，KbAutoStart() 却答 true（getter 没读那把键，或键名拼错一个字母）")
	}
	if ConfigFrom(kc).AutoStart {
		t.Error("ConfigFrom 没把那句 false 递进 kb.Config：整域行为照旧是「开」，界面却说真话")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("回读用户文件失败：%v", err)
	}
	if !strings.Contains(string(raw), "ai.kb.autoStart=false") {
		t.Error("加载一遍之后那一行不在了 ⇒ 这把键没登记进 userFileKeys，用户下一次保存设置会把它抹掉")
	}
}

// fakeKB 是 KBConfig 的替身：每个字段都是「配置服务会返回什么」，
// 零值表示留空/未配置，用来量回落分支。
type fakeKB struct {
	str    map[string]string
	ints   map[string]int
	floats map[string]float64
	longs  map[string]int64
	bools  map[string]bool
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

// bo 量的是真 getter 的形状：props.boolean 对「键缺席」与「留空」都回落到传进去的默认值，
// 而 ai.kb.autoStart 的默认是开。零值夹具如果按 map 零值给 false，就等于替身自己造出一个
// 「用户关掉了自动拉起」的事实——那条分支必须由显式 bools{"autoStart": false} 来量，不能白送。
func (f *fakeKB) bo(k string, def bool) bool {
	v, ok := f.bools[k]
	if !ok {
		return def
	}
	return v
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
func (f *fakeKB) KbAutoStart() bool          { return f.bo("autoStart", true) }

// TestConfigFromNilKeepsDefaults 传 nil（配置服务缺失）必须原样落到出厂默认而不是零值。
//
// 零值 Config 的 QdrantBaseURL 是空串＝整个知识库域关闭，那会让「装配失败」退化成静默禁用。
func TestConfigFromNilKeepsDefaults(t *testing.T) {
	if got := ConfigFrom(nil); !reflect.DeepEqual(got, DefaultConfig()) {
		t.Errorf("nil 配置没落到默认值：%+v", got)
	}
}

// TestConfigFromAutoStartPassthrough 自动拉起那枚旋钮的透传：没配＝开，显式关＝关。
//
// 两半都要量，因为这一枚的失败形状是「静默不做」：
//   - 只测「显式关」而默认读成关 → 出厂那次启动再也不会拉起向量库，而配置里一个字都没改过；
//   - 只测「没配」而显式关读成开 → 用户明确说了别起（向量库归别人管、另一个终端里那份），
//     程序照样抢端口，且面板那枚「停止」从此报的是「不是本程序起的」。
func TestConfigFromAutoStartPassthrough(t *testing.T) {
	if got := ConfigFrom(&fakeKB{}); !got.AutoStart {
		t.Error("没配 ai.kb.autoStart 时读成关：出厂默认（开）在这条路上失效了")
	}
	off := &fakeKB{bools: map[string]bool{"autoStart": false}}
	if got := ConfigFrom(off); got.AutoStart {
		t.Error("显式关掉却没透传：用户那份「别动我的向量库」被程序读成了开")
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
