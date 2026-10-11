//go:build cgo

package gemma

// 真模型这一侧的判据（A2/A5）：加载 174MB 权重、跑真推理，并把「补齐会不会改变向量」量出来。
//
// 为什么必须在这份二进制里量而不是拿 python 对拍：本机装不起来 onnxruntime 的 python 包
// （import 就段错误），而「同一句话单独跑和与长句同批跑是不是同一个向量」这件事
// 只有真正会用的那套运行时能回答。Go 侧自证比借一个跑不起来的 oracle 更实在。
//
// 没有模型的机器上这几格全部 skip——但注意：skip 不等于验过，真机跑过几次记在台账里。

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// realEngine 造一个指向真模型的引擎；本机没模型就 skip。
func realEngine(t *testing.T) *Engine {
	t.Helper()
	dir := cwdUpward()
	if dir == "" {
		t.Skip("本机没有 .mowen/models/" + modelSubdir + "，真模型判据量不了（skip 不等于验过）")
	}
	if !statOK(filepath.Join(dir, defaultModelFile)) || !statOK(filepath.Join(dir, defaultModelFile+weightsFileSuffix)) {
		t.Skip("本机缺 " + defaultModelFile + " 或其外部权重，真模型判据量不了")
	}
	c := kb.DefaultConfig()
	c.ModelDir = dir
	e := New(c).(*Engine)
	t.Cleanup(func() { _ = e.Close() })
	return e
}

// TestA2RealInferenceShape 一次真推理：维度、归一化、确定性。
func TestA2RealInferenceShape(t *testing.T) {
	e := realEngine(t)
	vecs, err := e.EmbedQueries([]string{"知识库节点怎么召回"})
	if err != nil {
		t.Fatalf("真推理失败: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != ModelDim {
		t.Fatalf("输出形状不对：%d 行 × %d 维", len(vecs), len(vecs[0]))
	}
	var sum float64
	for _, v := range vecs[0] {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatal("向量里有 NaN/Inf：量化图或自定义算子的输出没被正确读出来")
		}
		sum += float64(v) * float64(v)
	}
	// 图内已做 mean pooling 与 L2 归一化，所以模长必须是 1。
	// 它不是 1 只有两种解释：要么取错了输出张量（取到 last_hidden_state 之类），
	// 要么这份导出其实没在图里归一化——后者会让 minScore 的整个口径失效。
	if diff := math.Abs(sum - 1); diff > 1e-3 {
		t.Fatalf("句向量没归一化（模长²=%.6f）：minScore 的口径是按 cosine 定的", sum)
	}

	again, err := e.EmbedQueries([]string{"知识库节点怎么召回"})
	if err != nil {
		t.Fatal(err)
	}
	// 同一句话两次必须逐位相同：不同就说明批内状态或缓存串了味。
	for i := range vecs[0] {
		if vecs[0][i] != again[0][i] {
			t.Fatalf("同一句话两次推理第 %d 维不同（%v vs %v）：嵌入不确定，向量库会越用越乱",
				i, vecs[0][i], again[0][i])
		}
	}
}

// TestA2PaddingDoesNotChangeVector 补齐不能改变向量。
//
// 这是整个批量推理设计的承重墙：入库按 EmbedBatchSize 成批跑，检索单条跑，
// 两侧必须给出同一个向量，否则「入库时的向量」和「查询时能匹配上的向量」不是同一个东西。
// 症状很难查——维度对、模长对、检索照样有结果，只是分数系统性偏移。
func TestA2PaddingDoesNotChangeVector(t *testing.T) {
	e := realEngine(t)
	short := "怎么入库"
	long := "知识库把一篇文档切成若干块，每块重叠若干个字，再逐批送进嵌入模型算出向量。" +
		"这里刻意写得很长，目的是让与它同批的那条短句被补进 pad 位。"

	solo, err := e.EmbedPassages([]string{short})
	if err != nil {
		t.Fatal(err)
	}
	withLong, err := e.EmbedPassages([]string{short, long})
	if err != nil {
		t.Fatal(err)
	}
	// 反过来排一次：补齐发生在哪一行不该由顺序决定。
	reversed, err := e.EmbedPassages([]string{long, short})
	if err != nil {
		t.Fatal(err)
	}

	c1 := cosine(solo[0], withLong[0])
	c2 := cosine(solo[0], reversed[1])
	t.Logf("同批补齐余弦：单独 vs 与长句同批 = %.8f / %.8f", c1, c2)
	if c1 < 0.9999 || c2 < 0.9999 {
		t.Fatalf("同批补齐改变了向量：单独跑 vs 与长句同批 = %.6f / %.6f（要求 ≥0.9999）。\n"+
			"+ 先查 attention_mask 是不是把 pad 位标成了 1，再查会话是否按行分块（ragged batch）", c1, c2)
	}
	if d := maxAbsDiff(solo[0], withLong[0]); d > 1e-6 {
		t.Fatalf("补齐后向量逐位差最大 %.8f（应当只在浮点噪声级）", d)
	}
}

// TestA2QueryAndPassageChannelsDiffer 前缀必须真的把向量挪开。
//
// 同一句话走两侧，余弦应当明显低于 1（模型是 task-steered 的）。
// 这一格抓的是「前缀常量写了但没往下递」：那种错法维度对、模长对、单条自洽，
// 只有把两侧摆在一起比才露出来。
func TestA2QueryAndPassageChannelsDiffer(t *testing.T) {
	e := realEngine(t)
	text := "知识库节点怎么召回"
	q, err := e.EmbedQueries([]string{text})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.EmbedPassages([]string{text})
	if err != nil {
		t.Fatal(err)
	}
	c := cosine(q[0], p[0])
	rel, err := e.EmbedPassages([]string{"知识库节点先算查询向量，再到向量库里按余弦打分召回若干块。"})
	if err != nil {
		t.Fatal(err)
	}
	unrel, err := e.EmbedPassages([]string{"今天的天气不错，适合出门散步。"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := cosine(q[0], rel[0]), cosine(q[0], unrel[0])
	t.Logf("同句两侧 cos=%.4f；问答相关 %.4f vs 无关 %.4f", c, a, b)
	if c > 0.99 {
		t.Fatalf("同一句话的查询向量与段落向量几乎相同（cos=%.6f）：task 前缀没生效，检索质量会静默下降", c)
	}
	if c < 0.2 {
		t.Fatalf("查询与段落向量几乎无关（cos=%.6f）：多半是前缀文案与模型训练时不一致", c)
	}
	// 相关的问答比对不相关的要更接近：这是「功能真的有用」的最低门槛。
	if !(a > b+0.05) {
		t.Fatalf("检索方向不对：问答相关 %.4f 应当明显高于无关 %.4f", a, b)
	}
}

// TestA2EmptyAndControlBytes 空文本与含控制字节的文本都要给一个有限向量。
func TestA2EmptyAndControlBytes(t *testing.T) {
	e := realEngine(t)
	vecs, err := e.EmbedPassages([]string{"", "  ", "\x00\x01\x02"})
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range vecs {
		if len(v) != ModelDim {
			t.Fatalf("第 %d 条维度不对：%d", i, len(v))
		}
		for _, x := range v {
			if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
				t.Fatalf("第 %d 条向量里有 NaN/Inf", i)
			}
		}
	}
	// 空文本与纯空白文本必须给出同一个向量：两者都只喂模板。
	if d := maxAbsDiff(vecs[0], vecs[1]); d > 0 {
		t.Fatalf("空文本与纯空白文本的向量不同（最大差 %.8f）：模板那一支没走到", d)
	}
}

// TestA2TokenizerFileIsTheOne 真模型的加载路径必须落在同一个目录里：
// 词表与权重分处两地时，症状是「加载成功但分词是别家的」。
func TestA2TokenizerFileIsTheOne(t *testing.T) {
	dir := cwdUpward()
	if dir == "" {
		t.Skip("本机没有模型目录")
	}
	e := realEngine(t)
	p, err := e.paths()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(p.Dir) != filepath.Dir(dir) && p.Dir != dir {
		t.Fatalf("解析出的模型目录 %q 与探测到的 %q 不在同一处", p.Dir, dir)
	}
	if _, err := os.Stat(p.Tokenizer()); err != nil {
		t.Fatalf("词表路径拼错：%v", err)
	}
}

func cosine(a, b []float32) float64 {
	if len(a) != len(b) {
		return -1
	}
	var s, na, nb float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return -1
	}
	return s / (math.Sqrt(na) * math.Sqrt(nb))
}

func maxAbsDiff(a, b []float32) float64 {
	if len(a) != len(b) {
		return math.Inf(1)
	}
	var m float64
	for i := range a {
		if d := math.Abs(float64(a[i]) - float64(b[i])); d > m {
			m = d
		}
	}
	return m
}
