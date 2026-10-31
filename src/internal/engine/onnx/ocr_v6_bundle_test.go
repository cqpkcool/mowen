//go:build cgo

package onnx

import (
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/mowen/mowen-go/src/internal/engine"
)

// 本文件是「PP-OCRv6 那一本接进本包之后，端到端究竟跑出什么数」的尺子。
//
// 为什么必须现量而不是照抄官方读数：官方的 Hmean 是在它自己的 det 后处理（轮廓 + 多边形
// minAreaRect + box_thresh 过滤）上量的，而本包的后处理是**概率图上的轴对齐连通域**——
// 同一枚 unclip 系数在两种几何下铺出来的框高不一样（连通域只亮到字形核心，所以本包给 v4
// 量出的是 2.0，而 v4 自己 yml 里写的是 1.4/2.0 之间的另一套口径）。
// 于是「照 yml 抄 1.4」到底行不行，只能在这条链上量。

// e2eLineAccuracy 按产品入口 Recognize 的输出算两个读数：命中专属块的行数/该命中的行数，
// 以及把这些行的块按 x 拼回来之后的字准。
//
// 口径与 TestOcrRecognizeEndToEndUsesShippedSizes 里那一段逐字相同（同一条 joinLineText、
// 同一个 >=12px 门槛），两本模型共用这一把尺才有可比性；换口径必须一起换。
func e2eLineAccuracy(t *testing.T, p *PaddleOcrOnnx, rgb *image.RGBA, lines []gtLine) (float64, int, int) {
	t.Helper()
	blocks, err := p.Recognize(rgb)
	if err != nil {
		t.Fatalf("%s：Recognize 失败：%v", p.Name(), err)
	}
	boxes := make([]box, 0, len(blocks))
	for _, b := range blocks {
		boxes = append(boxes, box{b.X, b.Y, b.X + b.W, b.Y + b.H})
	}
	var totalErr, totalLen float64
	matched, want := 0, 0
	for _, l := range lines {
		if l.Size < ocrMinGuaranteedFontPx {
			continue
		}
		want++
		joined, dedicated := joinLineText(blocks, boxes, l, l.boxOf())
		if !dedicated {
			continue
		}
		matched++
		n := []rune(l.Text)
		totalErr += float64(levenshteinRune([]rune(joined), n))
		totalLen += math.Max(float64(len(n)), 1)
	}
	if want == 0 {
		t.Fatalf("夹具里没有 >=%dpx 的行 —— 这把尺是空转", ocrMinGuaranteedFontPx)
	}
	acc := 0.0
	if totalLen > 0 {
		acc = 1 - totalErr/totalLen
	}
	t.Logf("%s：块 %d 枚，专属命中 %d/%d 行，端到端字准 %.3f", p.Name(), len(blocks), matched, want, acc)
	return acc, matched, want
}

// TestPaddleV6BundleNumbers 钉「v6 这一档在本包的链上真的不比 v4 差，且档位取的那两枚读数就是最好的那枚」。
//
// 为什么这条是这档的上岗证而不是走过场：官方那份 Hmean 是在它自己的 det 后处理（轮廓 + 多边形
// minAreaRect + box_thresh）上量的，本包的后处理是概率图上的轴对齐连通域——同一枚 unclip 系数
// 在两种几何下铺出来的框高不一样。所以「照 yml 抄 0.2/1.4」到底行不行，只有在这条链上量才算数。
// 本机夹具实测（2026-10-28，同一张 1920x1080 夹具连跑两遍逐字复现，四枚候选全跑）：
//
//	v4 端到端 0.921（真值裁基线 0.915）｜v6 端到端 0.942（基线 0.924）
//
//	thresh 0.2 / unclip 1.4 = 0.942  ← yml 那一枚，也是四枚里最好的
//	thresh 0.2 / unclip 2.0 = 0.932
//	thresh 0.3 / unclip 1.4 = 0.942
//	thresh 0.3 / unclip 2.0 = 0.932
//
// 两枚读数里只有 unclip 在这条链上分得出高低（外扩到 2.0 会把相邻两行粘成一枚框），
// 而 thresh 0.2 与 0.3 在这张夹具上同分——所以「阈值不许被写死」那条判据不住在本函数，
// 住在 helper 自己的用例（ocr_det_params_test.go：一块卡在两枚阈值之间的亮区，检不检得出只由参数定）。
//
// 判据三条：命中不许为零、档位自己那枚读数不许低于候选里最好的那枚（改了就该红）、
// 整本不许低于同场 v4 的端到端（这档存在的理由就是它更高，掉下来就是假升级）。
func TestPaddleV6BundleNumbers(t *testing.T) {
	rgb, lines := loadOcrFixture(t)
	v6, err := newPaddleOcrOnnx(paddleV6Bundle)
	if err != nil {
		t.Skipf("本机没有 PP-OCRv6 那三件套（%v）—— 无引擎可量，本条不适用", err)
	}
	v4, err := NewPaddleOcrOnnx()
	if err != nil {
		t.Skipf("本机没有 PP-OCRv4（%v）—— 少了对照组，本条不适用", err)
	}

	acc4, hit4, want4 := e2eLineAccuracy(t, v4, rgb, lines)
	acc6, hit6, want6 := e2eLineAccuracy(t, v6, rgb, lines)
	if hit6 == 0 {
		t.Fatalf("v6 出厂读数（thresh=%.1f unclip=%.1f）一行都没命中专属块 —— 后处理几何完全不对，这档不能上",
			v6.bundle.detThresh, v6.bundle.detUnclip)
	}
	if hit6 < want6/2 {
		t.Fatalf("v6 只命中 %d/%d 行 —— 比出厂档的召回差一半，这档不能上", hit6, want6)
	}
	if base6 := recAccuracyAt(v6, rgb, lines, v6.bundle.recMaxW); acc6 < base6*e2eAccuracyTolerance {
		t.Errorf("v6 端到端字准 %.3f 低于它自己真值裁基线 %.3f 的八成 —— 检测那一步在吃掉识别质量", acc6, base6)
	}
	if acc6 < acc4 {
		t.Errorf("v6 端到端 %.3f（命中 %d/%d）低于同场 v4 的 %.3f（命中 %d/%d）—— "+
			"下拉框里这一档存在的全部理由就是它更高，掉下来就是假升级（对照的基线：v4 %.3f）",
			acc6, hit6, want6, acc4, hit4, want4, recAccuracyAt(v4, rgb, lines, v4.bundle.recMaxW))
	}

	// 候选读数：thresh 与 unclip 各取「yml 那一枚」与「本包出厂那一枚」，四组合全跑。
	// 只量档位自己那一枚的话，「抄错了一行 yml 于是长期用着一枚更差的数」这件事永远看不见。
	//
	// 四枚必须写成**字面量**，不许引用 v6DetThresh/v6DetUnclip/detUnclipRatio 那三个常量：
	// 引用常量的话，「把常量改坏」这一改法会同时挪走被判的与对照的那两枚，
	// best 与 acc6 一起掉，判据照样全绿（本机实测：thresh 改成 0.3 后四枚候选全给 0.932）。
	type cand struct {
		thresh float32
		unclip float64
	}
	cands := []cand{
		{float32(0.2), 1.4},
		{float32(0.2), 2.0},
		{float32(0.3), 1.4},
		{float32(0.3), 2.0},
	}
	best := -1.0
	for _, c := range cands {
		probe := *v6
		probe.bundle.detThresh = c.thresh
		probe.bundle.detUnclip = c.unclip
		acc, hit, _ := e2eLineAccuracy(t, &probe, rgb, lines)
		if hit == 0 {
			continue
		}
		if acc > best {
			best = acc
		}
		if c.thresh == v6.bundle.detThresh && c.unclip == v6.bundle.detUnclip && math.Abs(acc-acc6) > 1e-9 {
			t.Errorf("同一枚读数跑两次给了两个数（%.4f vs %.4f）—— 这把尺不可复现，后面的比较全部作废", acc, acc6)
		}
	}
	if acc6 < best-1e-9 {
		t.Errorf("档位里写的 thresh=%.1f unclip=%.1f 端到端 %.3f，候选里最好的是 %.3f —— "+
			"paddle_bundle.go 那两枚读数该换成量出来的那一枚，或说明为什么故意不用最好的",
			v6.bundle.detThresh, v6.bundle.detUnclip, acc6, best)
	}
}

// TestOcrBundlesModelAssumptions 逐本模型核对「bundle 里那两枚张量名与字典对齐方式还成立」。
//
// 为什么把两本一起过一遍而不只 v6：bundle 是这两本共用的形状，而这类假设漂了的症状
// 全是不报错的那一种——输出名漂 ⇒ 建会话失败 ⇒ 工厂静默选桩；类别数与字典对不上 ⇒
// buildCharList 落到兜底支 ⇒ 认得出字但字是错的。v6 那本尤其危险：它的字典是 50 语 18,708 枚，
// 而 v4 那本是 6,622 枚，「类别数 = len(dict)+2」这一条必须在**每一本自己**的字典上重验，
// 拿 v4 的绿推 v6 的绿就是这次移植最容易犯的错。
//
// 判据从模型文件里**读**（GetInputOutputInfo），不把名字与数字抄进测试——抄进来的数
// 只会证明代码与测试写了同一个值，证不了模型真是那个值。
func TestOcrBundlesModelAssumptions(t *testing.T) {
	if err := setupOrt(); err != nil {
		t.Fatalf("初始化 onnxruntime 失败：%v", err)
	}
	root, err := resolveModelsDir()
	if err != nil {
		t.Skipf("本机没有模型目录（%v）—— 无模型可核对，本条不适用", err)
	}
	for _, b := range []paddleBundle{paddleV4Bundle, paddleV6Bundle} {
		t.Run(b.label, func(t *testing.T) {
			dir := b.dir(root)
			if err := b.validate(dir); err != nil {
				t.Skipf("这一本的三件套不在盘上（%v）—— 本条不适用", err)
			}
			for _, c := range []struct {
				file           string
				wantIn, wantOu string
			}{
				{b.detFile, detInName, b.detOut},
				{b.recFile, recInName, b.recOut},
			} {
				ins, outs, err := ort.GetInputOutputInfo(filepath.Join(dir, c.file))
				if err != nil {
					t.Fatalf("读 %s 的张量信息失败：%v", c.file, err)
				}
				if len(ins) != 1 || len(outs) != 1 {
					t.Fatalf("%s 有 %d 个输入 / %d 个输出，本包只按单入单出接线", c.file, len(ins), len(outs))
				}
				if ins[0].Name != c.wantIn {
					t.Errorf("%s 输入张量名漂了：模型给 %q，bundle 按 %q 接线 —— 建会话会直接失败", c.file, ins[0].Name, c.wantIn)
				}
				if outs[0].Name != c.wantOu {
					t.Errorf("%s 输出张量名漂了：模型给 %q，bundle 按 %q 读结果 —— 建会话会直接失败", c.file, outs[0].Name, c.wantOu)
				}
			}
			// 字典 <-> 类别数：这一对决定空格落在哪一格，差一格的后果是整行错字且不报任何错。
			dict, err := loadDict(filepath.Join(dir, b.dictFile))
			if err != nil {
				t.Fatalf("读字典失败：%v", err)
			}
			classes, err := recOutputClasses(filepath.Join(dir, b.recFile))
			if err != nil {
				t.Fatalf("读识别模型输出类别数失败：%v", err)
			}
			if classes != len(dict)+2 && classes != len(dict)+1 {
				t.Errorf("len(dict)=%d 而类别数=%d：既不 +2 也不 +1，buildCharList 走的是兜底支 —— 解码对齐全靠运气",
					len(dict), classes)
			}
			cl := buildCharList(dict, classes)
			if len(cl) != classes {
				t.Fatalf("字符表长度 %d 与类别数 %d 不等 —— ctcDecode 里 bestIdx 直接索引它会越界", len(cl), classes)
			}
			if classes == len(dict)+2 && cl[classes-1] != " " {
				t.Errorf("字符表末位不是空格而是 %q —— 这一本的英文会全黏在一起", cl[classes-1])
			}
			t.Logf("len(dict)=%d classes=%d 对齐=%s", len(dict), classes, alignName(classes, len(dict)))
		})
	}
}

// v6EngineNameLit 是这一档在结果里对外的名字，测试这边**独立抄一份字面量**。
//
// 为什么不写成 paddleV6Bundle.engineName：那样两半永远同源，「把名字改成与 v4 同名」
// 这一改法在判据眼里等于没改。名字是可见出口（工具结果里的 engine 字段、面板上的那一句），
// 它是「这台机器实际跑了哪一本」唯一的证据，所以它是一份合同，合同两端要各写一遍。
const v6EngineNameLit = "paddle-ocr-v6-onnx"

// TestV6TierReachesItsOwnEngine 钉「工厂按档位点名，点到的就是那一本」，
// 以及「点名的那一本永远不许混进 local 那条兜底链」。
//
// 两条一起钉才有意义：只有正向那半，「v6 被顺手注册进兜底注册表」这种改法会全绿
// （本机 v4 排在链首，行为一点没变，那条由 TestV6IsNotInTheFallbackChain 静态拦），
// 而它的后果是没选 v6 的人突然换了模型（阈值与外扩系数跟着换，检出的框也变），
// 面板上写的仍是 local；只有反向那半，则「case 那一行被删」会一路落到 default 而无人报。
func TestV6TierReachesItsOwnEngine(t *testing.T) {
	root, err := resolveModelsDir()
	if err != nil {
		t.Skipf("本机没有模型目录（%v）—— 本条不适用", err)
	}
	if err := paddleV6Bundle.validate(paddleV6Bundle.dir(root)); err != nil {
		t.Skipf("本机没有 PP-OCRv6 那三件套（%v）—— 无引擎可点，本条不适用", err)
	}
	if got := engine.NewOcrEngineFor(engine.OcrSelection{Kind: engine.OcrTierV6}).Name(); got != v6EngineNameLit {
		t.Errorf("档位 %q 经工厂拿到的引擎自报 %q，应为 %q —— 下拉框里那一站是死的（选了它跑的是别家，或两本同名到分不出）",
			engine.OcrTierV6, got, v6EngineNameLit)
	}
	if got := paddleV6Bundle.engineName; got == paddleV4Bundle.engineName {
		t.Errorf("两本模型的 engineName 同为 %q：结果里那一栏再也分不出跑的是哪一本", got)
	}
	if err := paddleV4Bundle.validate(paddleV4Bundle.dir(root)); err == nil {
		if got := engine.NewOcrEngine().Name(); got != paddleV4Bundle.engineName {
			t.Errorf("local 那条兜底链挑中了 %q，应为出厂那一本 %q —— 点名档混进了兜底链",
				got, paddleV4Bundle.engineName)
		}
	}
}

// TestOcrBundleFilesSitWhereTheBundleSays 钉「bundle 说三件套住在哪一层，它们就真在那一层」。
//
// 这一条补的是上面那两条的藏身处：v6 的三件套在 PP-OCRv6/ 子目录里，而 v4 平铺在根下，
// subDir 或文件名一旦写错，validate 就找不到东西，于是每一本共用的那条判据都变成
// 「本机没有这个模型」而 **Skip**——skip 不是红，CI 与本机都看不见。
//
// 于是把「没装」与「接线写错」分开判，三种形状各一条：
//   - 指的那一层一枚都没有，但那几枚在别的层里出现 ⇒ subDir 写错（红）；
//   - 指的那一层里有它的兄弟文件、只差一两枚 ⇒ 这一本确实下过，是文件名写错（红）；
//   - 整台机器上都找不到 ⇒ 才是这台机器没装（跳过）。
func TestOcrBundleFilesSitWhereTheBundleSays(t *testing.T) {
	root, err := resolveModelsDir()
	if err != nil {
		t.Skipf("本机没有模型目录（%v）—— 本条不适用", err)
	}
	for _, b := range []paddleBundle{paddleV4Bundle, paddleV6Bundle} {
		t.Run(b.label, func(t *testing.T) {
			dir := b.dir(root)
			files := []string{b.detFile, b.recFile, b.dictFile}
			present, absent := 0, []string{}
			for _, name := range files {
				if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
					present++
					continue
				}
				absent = append(absent, name)
			}
			if present == len(files) {
				return
			}
			if present > 0 {
				t.Errorf("%s 在 %s 里只读到 %d/%d 枚，缺 %v —— 同层已经有它的兄弟文件，说明这一本确实下过，"+
					"是 bundle 里的文件名写错（症状：这一档永远报「模型缺失」，而盘上就躺着那一枚）",
					b.label, dir, present, len(files), absent)
				return
			}
			strays := 0
			for _, name := range absent {
				if found := findFileDir(root, name); found != "" && found != dir {
					t.Errorf("%s 的 %s 其实在 %s 下，可 bundle 指到 %s（subDir=%q 或这一枚文件名写错）—— "+
						"症状不是报错，而是这一档永远说「模型不在盘上」", b.label, name, found, dir, b.subDir)
					strays++
				}
			}
			if strays == 0 {
				t.Skipf("这一本真的不在盘上（缺 %v）—— 本条不适用", absent)
			}
		})
	}
}

// findFileDir 在模型目录的任意一层里找出某枚文件所在的目录，没有则回空串。
func findFileDir(root, name string) string {
	var hit string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() == name {
			hit = filepath.Dir(p)
			return filepath.SkipAll
		}
		return nil
	})
	return hit
}

// TestV6IsNotInTheFallbackChain 静态围栏：那一本只能走「按档位点名」的登记表，不许进兜底链。
//
// 为什么只能静态判：本机兜底链里 v4 排第一，「顺手把 v6 也 engine.RegisterOcr 进去」这条改法
// 在这台机器上一个字的行为都没变（NewOcrEngine 仍先拿到可用的 v4），行为判据抓不到；
// 有后果的是另一台只装了 v6 的机器——那里 local 档会突然换成 v6，阈值 0.3/外扩 2.0 变成
// 0.2/1.4，检出的框跟着变，而面板上写的仍是 local。
//
// 文本围栏只拦「接线写法」，证不了行为，所以它与本文件那两条 Name() 合同并肩：
// 那条管「点了 v6 拿到的是 v6」，这条管「没点 v6 时绝不偷偷换成 v6」。
func TestV6IsNotInTheFallbackChain(t *testing.T) {
	raw, err := os.ReadFile("register.go")
	if err != nil {
		t.Fatalf("读 register.go 失败：%v", err)
	}
	var code strings.Builder
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		code.WriteString(line)
		code.WriteByte('\n')
	}
	src := code.String()
	// 兜底注册只许一处（出厂那一本）。多一处就是点名档混进了 local 那条链。
	if n := strings.Count(src, "engine.RegisterOcr("); n != 1 {
		t.Errorf("register.go 里 engine.RegisterOcr( 出现 %d 次，应为 1 次 —— 点名档进兜底链后，"+
			"local 档跑哪一本取决于这台机器装了哪几本", n)
	}
	if !strings.Contains(src, "engine.RegisterOcrTier(engine.OcrTierV6") {
		t.Error("register.go 不再按档位登记 v6：这一档要么没接进来，要么接错了表")
	}
}
