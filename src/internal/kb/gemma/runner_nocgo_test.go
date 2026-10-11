//go:build !cgo

package gemma

// 判据 A5 的运行时那一半：CGO_ENABLED=0 的构建里，知识库域必须**照样在**，
// 却一次推理也不许假装做成——见 runner_nocgo.go 开头那段「为什么不给假向量」。
//
// 为什么单独一个带标签的文件：这些断言在 cgo 构建里恒不成立（`ortBuild` 是编译期常量），
// 硬塞进 engine_test.go 只会变成「只有换构建标记才跑」的暗桩。跑法写在这里，别靠猜：
//   CGO_ENABLED=0 go test ./src/internal/kb/gemma/ -run '^TestNoCgo' -v
// 不带 CGO_ENABLED=0 时这个文件根本不参与编译，于是「全绿」里没它——那正是这一族要防的假绿。

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// TestNoCgoAvailableNamesTheBuildNotTheFiles 不可用的原因必须点名「这份二进制」，而不是「缺哪个文件」。
//
// 顺序错的那种改法（先查文件、再查构建）在这一格红：那时纯 Go 构建会报「缺少嵌入模型文件」，
// 用户照那句去把 174MB 放好，仍然跑不了——真原因是这份构建没编进 ONNX Runtime。
// 所以这一格同时把夹具目录铺齐：文件全在，理由仍然只许说构建。
func TestNoCgoAvailableNamesTheBuildNotTheFiles(t *testing.T) {
	dir := writeMiniModelDir(t)
	e := New(kb.Config{ModelDir: dir, ModelFile: defaultModelFile})
	ok, why := e.Available()
	if ok {
		t.Fatal("非 cgo 构建报告可用——那意味着它打算拿什么算向量？")
	}
	if !strings.Contains(why, "CGO_ENABLED=0") {
		t.Fatalf("不可用的理由没点名构建方式：%q", why)
	}
	// 那句必须指向动作：换哪一份二进制。只说「不可用」等于把诊断推回用户。
	if !strings.Contains(why, "构建") {
		t.Fatalf("不可用的理由没给出可执行的动作（该换哪份构建）：%q", why)
	}
	// 反向断言：这句话里不许出现「文件」那类归因，否则就是查文件的分支排在了查构建前面。
	for _, wrong := range []string{"缺少", "未找到", "模型目录"} {
		if strings.Contains(why, wrong) {
			t.Fatalf("非 cgo 构建的不可用理由把锅推给了文件（%q 出现在 %q）——检查顺序应当是先构建后文件", wrong, why)
		}
	}

	// 顺序这一维只能靠「文件缺席」那一态量出来：目录齐备时两种先后写法给出的都是同一句话。
	// 指到一个哪儿都不存在的位置——这才是真实部署里最常见的那台机器（纯 Go 构建 + 没下模型），
	// 它必须仍然听到「换二进制」，而不是听到一句照做之后照样跑不通的「补文件」。
	missing := New(kb.Config{ModelDir: filepath.Join(t.TempDir(), "nope"), ModelFile: "no_such_zzz.onnx"})
	ok2, why2 := missing.Available()
	if ok2 {
		t.Fatal("模型文件都不在，非 cgo 构建却报告可用")
	}
	if !strings.Contains(why2, "CGO_ENABLED=0") {
		t.Fatalf("文件缺失时理由换了口径（应当始终是那句构建实话）：%q", why2)
	}
	for _, wrong := range []string{"缺少", "未找到", "no_such_zzz"} {
		if strings.Contains(why2, wrong) {
			t.Fatalf("Available 先查了文件再查构建（%q 出现在 %q）——纯 Go 构建里补全文件照样跑不了，这句是误导", wrong, why2)
		}
	}
}

// TestNoCgoEmbedIsUnavailableError 嵌入必须返回「不可用」这一类错误，而不是 panic 或普通错误。
//
// 为什么单独一格：`Unavailable` 与 `IsUnavailable` 是节点侧那句「知识库不可用（原因…）」的
// 唯一分类通道。它一旦被换成 `fmt.Errorf`，节点会走「检索失败」那条致命出口，
// 用户在画布上看到的就成了「这次查询错了」，而不是「这台机器上的这份构建干不了这活」。
func TestNoCgoEmbedIsUnavailableError(t *testing.T) {
	e := New(kb.DefaultConfig())
	_, err := e.EmbedPassages([]string{"一段中文"})
	if err == nil {
		t.Fatal("非 cgo 构建的嵌入调用居然成功")
	}
	if !kb.IsUnavailable(err) {
		t.Fatalf("错误没走「不可用」这一类（IsUnavailable=false）：%q", err.Error())
	}
	if !strings.Contains(err.Error(), "CGO_ENABLED=0") {
		t.Fatalf("错误文案与 Available 那句不同源：%q", err.Error())
	}
	if _, err := e.EmbedQueries([]string{"一段中文"}); err == nil || !kb.IsUnavailable(err) {
		t.Fatalf("查询侧必须与段落侧同判：%v", err)
	}
}

// TestNoCgoFactoryDegradesAndKeepsTheReason 工厂在这份构建里落到替身，且把那句原因原样递出去。
//
// 这一格管的是「装配点看不到 gemma 包」那一层：init 注册照旧发生（register.go 没有构建标签），
// 但选型时 `Available()` 报否，于是 `NewEmbedder` 返回替身、替身转述的正是 gemma 那句话。
// 少了这一格，「构建闸门」与「工厂降级」之间就断了一节：换一句文案、或把原因在拼接时丢掉，
// 节点上仍然只剩「知识库不可用」四个字。
func TestNoCgoFactoryDegradesAndKeepsTheReason(t *testing.T) {
	dir := writeMiniModelDir(t)
	got := kb.NewEmbedder(kb.Config{ModelDir: dir, ModelFile: defaultModelFile, MaxTokens: 128})
	if _, isStub := got.(kb.DisabledEmbedder); !isStub {
		t.Fatalf("非 cgo 构建里工厂选出了实现类（%T）——那它准备用什么算向量？", got)
	}
	ok, why := got.Available()
	if ok || !strings.Contains(why, "CGO_ENABLED=0") {
		t.Fatalf("替身转述的原因没带上 gemma 那句实话：ok=%v why=%q", ok, why)
	}
	// 这句更要紧：原因里必须点得出**是哪一枚候选报的否**。工厂在没收到任何候选时也会说一句
	// 带 CGO_ENABLED=0 的实话（stub.go 的兜底文案），只比对 substring 就会把「gemma 根本没注册」
	// 与「gemma 注册了但报了不可用」当成同一件事——前者是接线断了，后者才是这份构建的正常形状。
	if !strings.Contains(why, "embeddinggemma-2-onnx") {
		t.Fatalf("替身转述的原因里认不出 gemma 这枚候选（多半是它压根没被登记）：%q", why)
	}
	if _, err := got.EmbedPassages([]string{"一段中文"}); err == nil || !kb.IsUnavailable(err) {
		t.Fatalf("替身的嵌入调用必须报「不可用」：%v", err)
	}
	// 替身报的维度是 0 而不是 768：这一格钉的是「读数本身」而不是建集合那条路——
	// 那条路在 service.go 的 EnsureCollection 里先问 `Available()`，本来就走不到。
	// 记在这儿是因为它和上面那句同源：一份没 ONNX 的构建，任何读数都不许像能干活的样。
	if got.Dim() != 0 {
		t.Fatalf("替身 Dim()=%d，应为 0", got.Dim())
	}
}

// TestNoCgoCloseIsNoop 没加载过的东西关不掉，但也不许报错。
//
// 关停路径上的一个 error 会被 `cleanup` 记成一条失败日志，而这份构建从头到尾没碰过运行时：
// 报错本身就是假信息。
//
// 这里绕开 `New` 直接用包私有的 `newRunner`：`kb.Embedder` 那个接口上没有 Close（引擎的释放
// 是 gemma/kb.Service 之间的事），而这一格要量的正是那份非 cgo 的 newRunner 交出来的引擎。
func TestNoCgoCloseIsNoop(t *testing.T) {
	e := NewWithRunner(kb.DefaultConfig(), newRunner)
	if err := e.Close(); err != nil {
		t.Fatalf("未加载过的引擎 Close 报错：%v", err)
	}
	if _, err := e.EmbedPassages([]string{"一段中文"}); err == nil || !kb.IsUnavailable(err) {
		t.Fatalf("非 cgo 的 newRunner 交出的引擎必须报「不可用」而不是崩：%v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("加载失败之后 Close 仍应干净（关停路径要能跑完）：%v", err)
	}
	// Dim() 在未加载时报常量而不是 0：这条与构建方式无关，但只有这里能证明
	// 「非 cgo 构建并没有把引擎骨架一起删掉」（判据 A5 的「不是编译期消失」那一半）。
	if got := e.Dim(); got != ModelDim {
		t.Fatalf("非 cgo 构建里 Dim()=%d，应为 %d", got, ModelDim)
	}
}
