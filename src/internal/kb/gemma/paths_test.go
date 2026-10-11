package gemma

// 模型目录解析与就绪判据的测试：全部在临时目录里造，不碰本机那 174MB。
//
// 这一组的价值在「判据是不是真的会红」：checkFiles 少查一个文件、statOK 把目录当成文件，
// 症状都是「这台机器上刚好没事，换一台就报找不到模型」。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeStubModel 造一份最小可用的模型目录（三个文件都是空壳，只谈在不在）。
func writeStubModel(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{defaultModelFile, defaultModelFile + weightsFileSuffix, tokenizerFile} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
}

func TestFindModelsSubdirUpward(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "project")
	models := filepath.Join(root, ".mowen", "models", modelSubdir)
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	// 目录存在必须被认出来：这一格钉的正是「目录 vs 文件」那把尺子，
	// 它错一次的结果是向上探测永远探不到，而报出来的话是「本机没有模型目录」。
	if got := findModelsSubdirUpward(models); got != models {
		t.Fatalf("从模型目录本身出发应命中自己，实得 %q", got)
	}
	deep := filepath.Join(root, "src", "internal", "kb", "gemma")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findModelsSubdirUpward(deep); got != models {
		t.Fatalf("从深层子目录应向上命中 %q，实得 %q", models, got)
	}
	if got := findModelsSubdirUpward(filepath.Join(tmp, "other", "nested")); got != "" {
		t.Fatalf("无关目录不该误命中，实得 %q", got)
	}
	// 只有 .mowen/models 而没有 embeddinggemma-2 那一层：不该命中（命中了会把别家模型的目录当成本域模型）。
	only := filepath.Join(tmp, "p2", ".mowen", "models")
	if err := os.MkdirAll(only, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findModelsSubdirUpward(filepath.Join(tmp, "p2")); got != "" {
		t.Fatalf("缺 %s 那一层时不该命中，实得 %q", modelSubdir, got)
	}
}

func TestPathsPriority(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "given")
	writeStubModel(t, cfgDir)

	e := &Engine{cfg: fakeCfg()}
	e.cfg.ModelDir = cfgDir
	p, err := e.paths()
	if err != nil {
		t.Fatalf("配置指了目录就不该再探测: %v", err)
	}
	if p.Dir != cfgDir || p.ModelFile != defaultModelFile {
		t.Fatalf("配置目录没被采纳: %+v", p)
	}
	// 指到 models 根（而不是模型子目录）也要能用：填的人按「模型总目录」的口径写很常见。
	root := filepath.Join(tmp, "root2", ".mowen", "models")
	writeStubModel(t, filepath.Join(root, modelSubdir))
	e.cfg.ModelDir = root
	if p2, err := e.paths(); err != nil || p2.Dir != filepath.Join(root, modelSubdir) {
		t.Fatalf("指向 models 根时应进到 %s 那一层，实得 %q err=%v", modelSubdir, p2.Dir, err)
	}

	// 环境变量：配置缺席时它说了算（上一段已经把 ModelDir 设过，这里必须清掉再问，
	// 否则测的是「配置优先」而不是「环境变量兜底」）。
	envDir := filepath.Join(tmp, "env")
	writeStubModel(t, envDir)
	e.cfg.ModelDir = ""
	t.Setenv(modelDirEnv, envDir)
	if p3, err := e.paths(); err != nil || p3.Dir != envDir {
		t.Fatalf("环境变量目录没被采纳: %+v err=%v", p3, err)
	}
	// 配置与环境变量同时在场：配置赢。
	e.cfg.ModelDir = cfgDir
	if p3b, err := e.paths(); err != nil || p3b.Dir != cfgDir {
		t.Fatalf("配置应当压过环境变量: %+v err=%v", p3b, err)
	}
	e.cfg.ModelDir = ""

	// 两处都指了不存在的目录：错误里必须带「找的是什么文件、试过哪些目录、怎么修」。
	// 文件名同时要换成一个哪儿都不存在的：本机仓库里真有模型目录，向上探测会成功命中，
	// 那样这一格测的就不是「找不到」而是「找到了」——判据随机器变，正是最坏的一种测试。
	e.cfg.ModelDir = filepath.Join(tmp, "nope")
	t.Setenv(modelDirEnv, filepath.Join(tmp, "also-nope"))
	e.cfg.ModelFile = "no_such_model_zzz.onnx"
	if p4, err := e.paths(); err == nil {
		t.Fatalf("目录不存在却成功了: %+v", p4)
	} else if !strings.Contains(err.Error(), "no_such_model_zzz.onnx") || !strings.Contains(err.Error(), "ai.kb.modelDir") {
		t.Fatalf("报错没指向动作：%q", err.Error())
	} else if !strings.Contains(err.Error(), filepath.Base(tmp)) {
		t.Fatalf("报错里没交代试过哪些目录（用户只能靠猜）：%q", err.Error())
	}
}

func TestCheckFiles(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, modelSubdir)
	writeStubModel(t, dir)
	p := modelPaths{Dir: dir, ModelFile: defaultModelFile}
	if err := checkFiles(p); err != nil {
		t.Fatalf("三件套齐备却报错: %v", err)
	}

	// 逐个拆掉，每一个都必须红，且报错点名被拆掉的那个文件。
	cases := []struct {
		name   string
		rm     string
		wantIn string
	}{
		{"主文件", defaultModelFile, "缺少嵌入模型文件"},
		{"词表", tokenizerFile, "缺少分词器文件"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d2 := filepath.Join(tmp, "case-"+c.name)
			writeStubModel(t, d2)
			if err := os.Remove(filepath.Join(d2, c.rm)); err != nil {
				t.Fatal(err)
			}
			err := checkFiles(modelPaths{Dir: d2, ModelFile: defaultModelFile})
			if err == nil {
				t.Fatalf("少了 %s 却说就绪", c.rm)
			}
			if !strings.Contains(err.Error(), c.wantIn) {
				t.Fatalf("报错没点名：%q", err.Error())
			}
		})
	}

	// 权重那份：这份假图里没有 external_data 的引用，所以缺它不该红（自包含导出的形状）。
	d3 := filepath.Join(tmp, "selfcontained")
	writeStubModel(t, d3)
	if err := os.Remove(filepath.Join(d3, defaultModelFile+weightsFileSuffix)); err != nil {
		t.Fatal(err)
	}
	if err := checkFiles(modelPaths{Dir: d3, ModelFile: defaultModelFile}); err != nil {
		t.Fatalf("自包含导出（图里不引用外部权重）不该报错: %v", err)
	}

	// 反过来：图里写了外部权重的名字，缺文件必须红，而且要说清是「改名改的」还是「没下载全」。
	d4 := filepath.Join(tmp, "external")
	writeStubModel(t, d4)
	if err := os.Remove(filepath.Join(d4, defaultModelFile+weightsFileSuffix)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d4, defaultModelFile),
		[]byte("fake graph mentions "+defaultModelFile+weightsFileSuffix), 0o644); err != nil {
		t.Fatal(err)
	}
	err := checkFiles(modelPaths{Dir: d4, ModelFile: defaultModelFile})
	if err == nil {
		t.Fatal("图里引用了外部权重、文件却不在，checkFiles 放过了")
	}
	if !strings.Contains(err.Error(), "外部权重") {
		t.Fatalf("报错没解释外部权重这层: %q", err.Error())
	}

	// 主文件是目录而不是文件：statOK 必须拒绝（否则报错会推迟到 ORT 建会话那一步）。
	d5 := filepath.Join(tmp, "dirish")
	writeStubModel(t, d5)
	if err := os.Remove(filepath.Join(d5, defaultModelFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d5, defaultModelFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkFiles(modelPaths{Dir: d5, ModelFile: defaultModelFile}); err == nil {
		t.Fatal("模型主文件是个目录却说就绪")
	}
}

func TestModelFileName(t *testing.T) {
	e := &Engine{cfg: fakeCfg()}
	if got := e.modelFileName(); got != defaultModelFile {
		t.Fatalf("默认文件名漂移: %q", got)
	}
	e.cfg.ModelFile = "  model_q4.onnx  "
	if got := e.modelFileName(); got != defaultModelFile {
		t.Fatalf("没去空白: %q", got)
	}
	// 填了整条路径也只取文件名：拼出来的报错必须始终是「目录 + 文件名」。
	e.cfg.ModelFile = "C:/models/model_fp16.onnx"
	if got := e.modelFileName(); got != "model_fp16.onnx" {
		t.Fatalf("没取 Base: %q", got)
	}
}
