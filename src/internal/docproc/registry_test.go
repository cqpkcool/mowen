package docproc

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// stub 一条可控的引擎：能力表由测试给，行为由钩子改。
type stub struct {
	*spi.BaseEngine
	readFn func(o spi.ReadOptions) (*spi.ReadResult, error)
}

func newStub(name string, caps []spi.Capability, exts []spi.Ext) *stub {
	return &stub{BaseEngine: spi.NewBaseEngine(name, exts, caps, nil)}
}

func (s *stub) Read(inAbs string, o spi.ReadOptions) (*spi.ReadResult, error) {
	if s.readFn != nil {
		return s.readFn(o)
	}
	return &spi.ReadResult{Markdown: s.Name() + " 的输出", Engine: s.Name()}, nil
}

func (s *stub) Write(md, dstAbs string, o spi.WriteOptions) error { return nil }

func (s *stub) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	return &spi.PatchReport{}, nil
}

// unavailable 一条「装着但跑不起来」的引擎，用于验证回退链的可用性过滤。
type unavailable struct {
	*stub
	available bool
}

func (u *unavailable) Available() bool { return u.available }

func TestFactoryMatrixMatchesEngineCapabilities(t *testing.T) {
	r := NewDefault()
	want := map[spi.Ext][]spi.Capability{
		spi.ExtDocx: {spi.CapRead, spi.CapPatch, spi.CapWrite},
		spi.ExtXlsx: {spi.CapRead, spi.CapPatch},
		// 新版 Excel 的另外四形：与 xlsx 同格同档（同一套包、同一台引擎、同一条字节级 splice）。
		spi.ExtXlsm: {spi.CapRead, spi.CapPatch},
		spi.ExtXlt:  {spi.CapRead, spi.CapPatch},
		spi.ExtXltm: {spi.CapRead, spi.CapPatch},
		spi.ExtXlam: {spi.CapRead, spi.CapPatch},
		spi.ExtPptx: {spi.CapRead, spi.CapPatch},
		spi.ExtPdf:  {spi.CapRead},
		spi.ExtDoc:  {spi.CapRead},
	}
	for _, cell := range r.Matrix() {
		list := want[cell.Ext]
		found := false
		for _, c := range list {
			if c == cell.Cap {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("多出一格 %s/%s（%v）：能力表与工厂不一致", cell.Ext, cell.Cap, cell.Engines)
		}
		if len(cell.Engines) == 0 {
			t.Errorf("%s/%s 这格挂着引擎名单却为空", cell.Ext, cell.Cap)
		}
	}
	for ext, caps := range want {
		for _, cap := range caps {
			if _, err := r.Pick(cap, ext); err != nil {
				t.Errorf("%s/%s 应该可用，实得 %v", ext, cap, err)
			}
		}
	}
	// 三个「不该有」的格子单独钉住：它们正是各引擎被明确排除的那几档，
	// 一旦有人图省事给 xlsx/pdf 挂上 Write，用户就会拿到一份掉公式或损坏的文件。
	// .doc 那两格同理：它的正文按 piece 分散存在流里，改了会打不开。
	// Excel 另外四形各钉一格 write：理由与 xlsx 同一条，而宏工作簿还多掉一样东西——vbaProject.bin。
	for _, pair := range [][2]string{
		{"write", string(spi.ExtXlsx)}, {"write", string(spi.ExtPdf)}, {"patch", string(spi.ExtPdf)},
		{"write", string(spi.ExtDoc)}, {"patch", string(spi.ExtDoc)},
		{"write", string(spi.ExtXlsm)}, {"write", string(spi.ExtXlt)},
		{"write", string(spi.ExtXltm)}, {"write", string(spi.ExtXlam)},
	} {
		if _, err := r.Pick(spi.Capability(pair[0]), spi.Ext(pair[1])); !errors.Is(err, spi.ErrUnsupportedCap) {
			t.Errorf("%s .%s 应报 ErrUnsupportedCap，实得 %v", pair[0], pair[1], err)
		}
	}
}

func TestFactoryDefaultIsSameRegistry(t *testing.T) {
	if Default() != Default() {
		t.Error("Default() 每次给出不同的表：同一文件两次转换可能走不同引擎，且无从解释")
	}
	if len(Default().Matrix()) == 0 {
		t.Error("Default() 没挂上任何引擎")
	}
}

func TestPickOrderIsRegistrationOrder(t *testing.T) {
	r := NewRegistry()
	first := newStub("first", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx})
	second := newStub("second", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx})
	r.Register(spi.CapRead, spi.ExtDocx, first)
	r.Register(spi.CapRead, spi.ExtDocx, second)
	cands, err := r.Pick(spi.CapRead, spi.ExtDocx)
	if err != nil {
		t.Fatal(err)
	}
	if cands[0].Name() != "first" || cands[1].Name() != "second" {
		t.Errorf("回退顺序变了：%v", []string{cands[0].Name(), cands[1].Name()})
	}
	r.Register(spi.CapRead, spi.ExtDocx, newStub("first", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx}))
	if got, _ := r.Pick(spi.CapRead, spi.ExtDocx); len(got) != 2 {
		t.Errorf("同名引擎重复挂载应被拒，实得 %d 条", len(got))
	}
}

func TestReadRecordsWhichEngineWasUsed(t *testing.T) {
	r := NewRegistry()
	broken := newStub("broken", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx})
	broken.readFn = func(spi.ReadOptions) (*spi.ReadResult, error) { return nil, errors.New("解码器炸了") }
	working := newStub("working", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx})
	working.readFn = func(spi.ReadOptions) (*spi.ReadResult, error) {
		return &spi.ReadResult{Markdown: "ok"}, nil // 引擎名没填，注册表必须补上
	}
	r.Register(spi.CapRead, spi.ExtDocx, broken)
	r.Register(spi.CapRead, spi.ExtDocx, working)
	res, err := r.Read("a.docx", spi.ReadOptions{})
	if err != nil {
		t.Fatalf("应回退到第二条，实得 %v", err)
	}
	if res.Engine != "working" {
		t.Errorf("Engine=%q，回退链必须记账最终采用者", res.Engine)
	}
}

func TestUnsupportedErrorShortCircuitsFallback(t *testing.T) {
	r := NewRegistry()
	skipMe := newStub("should_not_be_tried", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx})
	skipMe.readFn = func(spi.ReadOptions) (*spi.ReadResult, error) {
		return nil, spi.UnsupportedCap(spi.CapRead, spi.ExtDocx)
	}
	r.Register(spi.CapRead, spi.ExtDocx, skipMe)
	_, err := r.Read("a.docx", spi.ReadOptions{})
	if !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Fatalf("结构性事实应短路，实得 %v", err)
	}
	if strings.Contains(err.Error(), "已依次尝试") {
		t.Errorf("短路后不该再报回退链：%v", err)
	}
}

func TestAllEnginesUnavailableIsDistinctError(t *testing.T) {
	r := NewRegistry()
	u := &unavailable{stub: newStub("pandoc", []spi.Capability{spi.CapRead}, []spi.Ext{spi.ExtDocx})}
	r.Register(spi.CapRead, spi.ExtDocx, u)
	if _, err := r.Pick(spi.CapRead, spi.ExtDocx); !errors.Is(err, spi.ErrEngineUnavailable) {
		t.Fatalf("引擎都在但都不可用应报 ErrEngineUnavailable，实得 %v", err)
	}
	// 与「这格式压根不支持」是两种解法（补引擎 vs 换格式），错误必须是两句话。
	if _, err := r.Pick(spi.CapRead, spi.Ext("odt")); !errors.Is(err, spi.ErrUnsupportedExt) {
		t.Errorf("没有读者的格式应报 ErrUnsupportedExt，实得 %v", err)
	}
	u.available = true
	if _, err := r.Pick(spi.CapRead, spi.ExtDocx); err != nil {
		t.Errorf("引擎可用后这格就该取到：%v", err)
	}
}

func TestRegistryRejectsUnknownExtension(t *testing.T) {
	r := NewDefault()
	for _, name := range []string{"notes.txt", "a.ppt", "a.xls", "a.rtf", "a.odt", "a"} {
		if _, err := r.Read(name, spi.ReadOptions{}); !errors.Is(err, spi.ErrUnsupportedExt) {
			t.Errorf("%s 应落 ErrUnsupportedExt，实得 %v", name, err)
		}
	}
	// .doc 现在在这条闸的另一侧：它认得，读不动的是文件本身。
	// 混成一句「不支持的文档格式」会让人以为换格式是解法，而真实解法是这份文件坏了。
	if _, err := r.Read("a.doc", spi.ReadOptions{}); errors.Is(err, spi.ErrUnsupportedExt) {
		t.Errorf(".doc 已被识别，不该再落 ErrUnsupportedExt，实得 %v", err)
	}
}

func TestWriteChoosesTargetExtension(t *testing.T) {
	r := NewRegistry()
	dx := newStub("dx", []spi.Capability{spi.CapWrite}, []spi.Ext{spi.ExtDocx})
	r.Register(spi.CapWrite, spi.ExtDocx, dx)
	if err := r.Write("# hi", "out.docx", spi.WriteOptions{}); err != nil {
		t.Errorf("选路判据应是目标扩展名，实得 %v", err)
	}
	if err := r.Write("# hi", "out.pdf", spi.WriteOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("PDF 回写必须被拒（会产出损坏文件），实得 %v", err)
	}
}

func TestPatchThroughDefaultRegistry(t *testing.T) {
	r := NewDefault()
	rep, err := r.Patch("a.docx", []spi.Edit{{Anchor: "p:0", NewText: "x"}})
	if err == nil {
		t.Fatalf("指向不存在的文件却成功了：%+v", rep)
	}
	// 空清单是「用户没说改哪」，与「改不动」是两回事，必须各自报清楚。
	if _, err := r.Patch("a.docx", nil); err == nil || !strings.Contains(err.Error(), "任何改写项") {
		t.Errorf("空改写清单应报「没有任何改写项」，实得 %v", err)
	}
	if err := r.Write("x", "y.pptx", spi.WriteOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("pptx 新建尚未接入，应报 ErrUnsupportedCap，实得 %v", err)
	} else if !strings.Contains(err.Error(), "write") || !strings.Contains(err.Error(), "pptx") {
		t.Errorf("错误文案要带上被拒的操作与格式：%v", err)
	}
}
