package gemma

// 引擎这一层的行为测试：前缀、补齐、掩码、截断、条数、加载失败的记忆。
//
// 全部走注入的假 runner：这一层要证的都不是 ONNX 的事，而是「递给模型的东西对不对」。
// 真模型的形状由 runner_cgo.go 里那次探测推理把守（A2/A5 走的是另外两本账）。

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// recorder 记下每一次收到的批次，向量按行号填（内容本身不重要，重要的是收发了什么）。
type recorder struct {
	batches []batch
	dim     int
	err     error
	closes  int
	gotRun  int
}

func (r *recorder) Run(b batch) ([][]float32, error) {
	r.gotRun++
	cp := batch{Width: b.Width, IDs: make([][]int32, len(b.IDs)), Mask: make([][]int32, len(b.Mask))}
	for i, row := range b.IDs {
		cp.IDs[i] = append([]int32(nil), row...)
	}
	for i, row := range b.Mask {
		cp.Mask[i] = append([]int32(nil), row...)
	}
	r.batches = append(r.batches, cp)
	if r.err != nil {
		return nil, r.err
	}
	out := make([][]float32, len(b.IDs))
	for i := range out {
		out[i] = make([]float32, r.dim)
		out[i][0] = float32(i + 1)
	}
	return out, nil
}

func (r *recorder) Close() error { r.closes++; return nil }
func (r *recorder) Dim() int     { return r.dim }

func fakeCfg() kb.Config {
	c := kb.DefaultConfig()
	c.ModelFile = defaultModelFile
	return c
}

// newEngineWithRecorder 造一个「模型目录用夹具、推理用假会话」的引擎。
func newEngineWithRecorder(t *testing.T, cfg kb.Config, r *recorder) *Engine {
	t.Helper()
	dir := writeMiniModelDir(t)
	cfg.ModelDir = dir
	return NewWithRunner(cfg, func(modelPaths) (runner, error) { return r, nil })
}

func TestEnginePrefixesAreDifferentPerChannel(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)

	text := "ab cd"
	q, err := e.EmbedQueries([]string{text})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.EmbedPassages([]string{text})
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 || len(p) != 1 {
		t.Fatalf("条数不对 q=%d p=%d", len(q), len(p))
	}
	if len(rec.batches) != 2 {
		t.Fatalf("期望两次推理，实得 %d", len(rec.batches))
	}
	// 期望值由夹具词表当场算出，不是抄来的数字：前缀常量一改，这两条断言跟着变才对。
	wantQ := func(tok *bpe, s string) []int32 { return tok.Encode(queryPrefix + s) }
	wantP := func(tok *bpe, s string) []int32 { return tok.Encode(passagePrefix + s) }
	tok := loadMiniBPE(t)
	if got := rec.batches[0].IDs[0]; !eqIDs(got, wantQ(tok, text)) {
		t.Errorf("查询侧词元不对\n 期望 %v\n 实得 %v", wantQ(tok, text), got)
	}
	if got := rec.batches[1].IDs[0]; !eqIDs(got, wantP(tok, text)) {
		t.Errorf("段落侧词元不对\n 期望 %v\n 实得 %v", wantP(tok, text), got)
	}
	if eqIDs(rec.batches[0].IDs[0], rec.batches[1].IDs[0]) {
		t.Fatal("两侧前缀算出了同一串词元：task-steering 没生效，检索质量会静默下降")
	}
	if !strings.HasPrefix(queryPrefix, "task:") || !strings.HasPrefix(passagePrefix, "title:") {
		t.Fatalf("前缀文案与模型仓库的口径不符：%q / %q", queryPrefix, passagePrefix)
	}
}

func TestEnginePadsAndMasks(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)

	// 长短两条：短的补 <pad>(0)，掩码补 0；长的不动。
	if _, err := e.EmbedPassages([]string{"ab", "a"}); err != nil {
		t.Fatal(err)
	}
	b := rec.batches[0]
	long := loadMiniBPE(t).Encode(passagePrefix + "ab")
	short := loadMiniBPE(t).Encode(passagePrefix + "a")
	if b.Width != len(long) {
		t.Fatalf("宽度应取最长行 %d，实得 %d", len(long), b.Width)
	}
	if len(b.IDs[0]) != b.Width || len(b.IDs[1]) != b.Width {
		t.Fatalf("补齐没做到等宽：%d / %d", len(b.IDs[0]), len(b.IDs[1]))
	}
	if !eqIDs(b.IDs[0], long) {
		t.Errorf("最长行被改动了：%v vs %v", b.IDs[0], long)
	}
	for i, id := range short {
		if b.IDs[1][i] != id {
			t.Fatalf("短行前缀没原样保留：第 %d 位 %d 应为 %d", i, b.IDs[1][i], id)
		}
	}
	for i := len(short); i < b.Width; i++ {
		if b.IDs[1][i] != padTokenID {
			t.Errorf("第 %d 位没补 <pad>：%d", i, b.IDs[1][i])
		}
		if b.Mask[1][i] != 0 {
			t.Errorf("补出来的位置掩码必须是 0，实得 %d", b.Mask[1][i])
		}
	}
	for i := range b.Mask[0] {
		if b.Mask[0][i] != 1 {
			t.Errorf("最长行不该有 0 掩码：第 %d 位", i)
		}
	}
	if len(b.Mask) != len(b.IDs) {
		t.Fatalf("掩码行数 %d 与词元行数 %d 不同形", len(b.Mask), len(b.IDs))
	}
}

func TestEngineEmptyTextGetsTemplateOnly(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)
	if _, err := e.EmbedPassages([]string{""}); err != nil {
		t.Fatal(err)
	}
	got := rec.batches[0].IDs[0]
	// 空文本进模型必须是 <bos><eos>，不能是零长行：零长行会产出一个与内容无关的向量，
	// 而它照样会被当成「这篇文档的向量」写进库。
	if !eqIDs(got, []int32{2, 1}) {
		t.Fatalf("空文本的词元是 %v，期望 <bos><eos>=[2 1]", got)
	}
	// 全篇都是特殊词元字面量的文档（剥完就空了）同一条路。
	if _, err := e.EmbedQueries([]string{"<|tool_call|>"}); err != nil {
		t.Fatal(err)
	}
	if got := rec.batches[1].IDs[0]; !eqIDs(got, []int32{2, 1}) {
		t.Fatalf("剥完特殊词元后要落回模板，实得 %v", got)
	}
}

func TestEngineTruncatesToMaxTokens(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	cfg := fakeCfg()
	cfg.MaxTokens = 6
	e := newEngineWithRecorder(t, cfg, rec)

	long := strings.Repeat("ab ", 200)
	if _, err := e.EmbedPassages([]string{long}); err != nil {
		t.Fatal(err)
	}
	got := rec.batches[0].IDs[0]
	if len(got) != 6 {
		t.Fatalf("截断到 %d 个词元失败，实得 %d", cfg.MaxTokens, len(got))
	}
	if got[0] != 2 || got[len(got)-1] != 1 {
		t.Fatalf("截断把模板两头丢了：%v", got)
	}
	// MaxTokens 非法（0 或负）时必须回落到出厂默认，而不是「一条都不截」。
	rec2 := &recorder{dim: ModelDim}
	cfg2 := fakeCfg()
	cfg2.MaxTokens = 0
	e2 := newEngineWithRecorder(t, cfg2, rec2)
	if _, err := e2.EmbedPassages([]string{long}); err != nil {
		t.Fatal(err)
	}
	if len(rec2.batches[0].IDs[0]) <= 6 {
		t.Fatalf("MaxTokens=0 应当回落默认值，实得行长 %d", len(rec2.batches[0].IDs[0]))
	}
}

func TestEngineRunnerCountMismatchIsError(t *testing.T) {
	// 假 runner 少给一行：必须报错，不能让调用方拿着错位向量入库。
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)
	raw, err := e.embed([]string{"a", "b", "c"}, passagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 3 {
		t.Fatalf("条数 %d", len(raw))
	}
	short := &shortRunner{inner: rec}
	e2 := NewWithRunner(kb.Config{ModelDir: writeMiniModelDir(t), ModelFile: defaultModelFile, MaxTokens: 128},
		func(modelPaths) (runner, error) { return short, nil })
	if _, err := e2.EmbedPassages([]string{"a", "b", "c"}); err == nil {
		t.Fatal("runner 少回一行却被当成成功")
	} else if !strings.Contains(err.Error(), "条数") {
		t.Fatalf("报错没点名条数：%q", err.Error())
	}
}

// shortRunner 永远少回一行。
type shortRunner struct{ inner *recorder }

func (s *shortRunner) Run(b batch) ([][]float32, error) {
	out, err := s.inner.Run(b)
	if err != nil {
		return nil, err
	}
	if len(out) > 0 {
		return out[:len(out)-1], nil
	}
	return out, nil
}
func (s *shortRunner) Close() error { return nil }
func (s *shortRunner) Dim() int     { return ModelDim }

func TestEngineNoTextsNoRun(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)
	q, err := e.EmbedQueries(nil)
	if err != nil || len(q) != 0 {
		t.Fatalf("空输入应当是 (nil, nil)，实得 %v / %v", q, err)
	}
	if rec.gotRun != 0 {
		t.Fatalf("空输入却跑了 %d 次推理", rec.gotRun)
	}
}

func TestEngineRemembersLoadFailure(t *testing.T) {
	calls := 0
	boom := errors.New("模型文件读不动")
	dir := writeMiniModelDir(t)
	e := NewWithRunner(kb.Config{ModelDir: dir, ModelFile: defaultModelFile, MaxTokens: 128},
		func(modelPaths) (runner, error) { calls++; return nil, boom })
	for i := 0; i < 3; i++ {
		if _, err := e.EmbedPassages([]string{"ab"}); err == nil {
			t.Fatalf("第 %d 次加载失败却被当成成功", i)
		}
	}
	// 只准试一次：重复重试等于每次提问都读一遍 174MB，而这正是加载失败最常见的形状。
	if calls != 1 {
		t.Fatalf("构造会话试了 %d 次，应当只记一次失败", calls)
	}
	// 「加载失败不污染 Available」这条只在 cgo 构建里量得出来：Available 在非 cgo 构建里
	// 无条件报「这份二进制没编进 ONNX」（判据 A5，见 runner_nocgo_test.go），与夹具目录齐不齐无关。
	if ortBuild {
		if _, why := e.Available(); why != "" {
			t.Fatalf("夹具目录三件套齐备，Available 却说不可用：%q", why)
		}
	}
}

func TestEngineRejectsWrongDimAndCloses(t *testing.T) {
	rec := &recorder{dim: 512}
	dir := writeMiniModelDir(t)
	e := NewWithRunner(kb.Config{ModelDir: dir, ModelFile: defaultModelFile, MaxTokens: 128},
		func(modelPaths) (runner, error) { return rec, nil })
	_, err := e.EmbedPassages([]string{"ab"})
	if err == nil {
		t.Fatal("模型输出 512 维而常量是 768，居然放过了")
	}
	if !strings.Contains(err.Error(), "维度") {
		t.Fatalf("报错没点名维度：%q", err.Error())
	}
	if rec.closes != 1 {
		t.Fatalf("维度不符的会话没被关掉（closes=%d）", rec.closes)
	}
	// Dim() 在未加载时必须报常量而不是 0：集合创建用的就是它，报 0 会建出一个零维集合。
	fresh := NewWithRunner(fakeCfg(), func(modelPaths) (runner, error) { return &recorder{dim: ModelDim}, nil })
	if got := fresh.Dim(); got != ModelDim {
		t.Fatalf("未加载时 Dim()=%d，应为 %d", got, ModelDim)
	}
}

func TestEngineAvailableReasonMatchesBuildMode(t *testing.T) {
	// 故意指到一个哪儿都不存在的位置：ModelDir 留空在本机会被向上探测命中真模型目录，
	// 那就不是一条能跨机器判红绿的了。
	e := NewWithRunner(kb.Config{ModelDir: filepath.Join(t.TempDir(), "nope"), ModelFile: "no_such_zzz.onnx"},
		func(modelPaths) (runner, error) { return &recorder{dim: ModelDim}, nil })
	ok, why := e.Available()
	if ok {
		t.Fatal("模型目录不存在却报告可用")
	}
	if ortBuild {
		// cgo 构建里 Available 只问文件：报错必须能指向动作（去找哪个文件、改哪个配置）。
		if !strings.Contains(why, "未找到") || !strings.Contains(why, "no_such_zzz.onnx") {
			t.Fatalf("cgo 构建的不可用理由没点名文件：%q", why)
		}
		return
	}
	// 非 cgo 构建里这句话必须是「换二进制」而不是「换文件」：前者才是那台机器上的真原因。
	if !strings.Contains(why, "CGO_ENABLED=0") {
		t.Fatalf("非 cgo 构建的不可用理由没点名 CGO：%q", why)
	}
}

// TestEngineAvailableOnRepoModel 本机装了模型时，默认配置必须报「可用」。
//
// 这一格是向上探测的真机凭证：它没命中就 skip，但 skip 的理由（这台机器上没有 174MB）
// 与「探测逻辑坏了」是两件事，所以探测本身在 TestFindModelsSubdirUpward 里无条件量。
//
// 只在 cgo 构建里跑：非 cgo 那份二进制即便文件齐备也必须报不可用（判据 A5），
// 那一侧的对偶形状——「文件在，仍然说没 ONNX」——由 runner_nocgo_test.go 钉，两边合起来才盖住
// 「Available 究竟在问什么」这一条。
func TestEngineAvailableOnRepoModel(t *testing.T) {
	if !ortBuild {
		t.Skip("这一格量的是「文件齐 ⇒ 可用」，非 cgo 构建里恒不成立（对偶格见 runner_nocgo_test.go）")
	}
	if cwdUpward() == "" {
		t.Skip("本机没有 .mowen/models/" + modelSubdir + "，真机可用性这一格量不了")
	}
	e := New(kb.DefaultConfig())
	if ok, why := e.Available(); !ok {
		t.Fatalf("本机模型目录里三件套齐备却报告不可用：%q", why)
	}
}

func TestEngineCloseReleasesAndIsIdempotent(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)
	if _, err := e.EmbedPassages([]string{"ab"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if rec.closes != 1 {
		t.Fatalf("Close 没往下递（closes=%d）", rec.closes)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("第二次 Close 报错: %v", err)
	}
	if rec.closes != 1 {
		t.Fatalf("第二次 Close 又关了一回（closes=%d）", rec.closes)
	}
	// Close 之后要能重新加载，否则一次关闭就把引擎废了。
	if _, err := e.EmbedPassages([]string{"ab"}); err != nil {
		t.Fatalf("Close 后无法再用: %v", err)
	}
}

func TestEngineStatusLine(t *testing.T) {
	rec := &recorder{dim: ModelDim}
	e := newEngineWithRecorder(t, fakeCfg(), rec)
	line := e.StatusLine()
	if !strings.Contains(line, "embeddinggemma-2-onnx") {
		t.Fatalf("诊断行没点名引擎：%q", line)
	}
	// 下面两句走的是「Available 说可用」那条分支，非 cgo 构建里 Available 恒报不可用（A5），
	// 那句诊断行的形状由 runner_nocgo_test.go 单独钉。
	if ortBuild {
		if !strings.Contains(line, defaultModelFile) {
			t.Fatalf("未加载时诊断行要说出加载的是哪个文件：%q", line)
		}
	}
	if _, err := e.EmbedPassages([]string{"ab"}); err != nil {
		t.Fatal(err)
	}
	if ortBuild {
		if line := e.StatusLine(); !strings.Contains(line, "已加载") {
			t.Fatalf("加载后诊断行仍说未加载：%q", line)
		}
	}
}

func TestPadBatchShape(t *testing.T) {
	// helper 自己的口径：等宽、掩码与行长一一对应、补齐位是 pad。
	b := padBatch([][]int32{{4, 5}, {6}}, 3)
	if b.Width != 3 || len(b.IDs) != 2 || len(b.Mask) != 2 {
		t.Fatalf("形状不对: %+v", b)
	}
	if !eqIDs(b.IDs[0], []int32{4, 5, 0}) || !eqIDs(b.IDs[1], []int32{6, 0, 0}) {
		t.Fatalf("补齐结果不对: %v / %v", b.IDs[0], b.IDs[1])
	}
	if !eqIDs(b.Mask[0], []int32{1, 1, 0}) || !eqIDs(b.Mask[1], []int32{1, 0, 0}) {
		t.Fatalf("掩码结果不对: %v / %v", b.Mask[0], b.Mask[1])
	}
}
