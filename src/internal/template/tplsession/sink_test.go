package tplsession

// sink_test.go：适配器那三件事——nil 必须交出一枚**nil 接口**、每一轮的每个字段原样落在盘上、
// 产物真写进会话目录并在档案里留下量得出来的指针。
//
// 这一族只测「搬运」，不重复 session_test.go 对 Session 本体的判据：截断、补 Total、sha1 那些
// 规矩归本包，适配器要证的只是它**没有绕过**它们（所以每例都从盘上读回，不看内存副本）。

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
)

// TestSinkNilReturnsNilInterface nil 会话必须交出一枚等于 nil 的接口。
//
// 这是全套里最容易改坏的一处：写成 `return &sink{s: sess}` 不加判空，编译照过、本包的
// nil 安全照旧，盘上也照样什么都没有——而 tplimport 那几处上报判的是 `sink != nil`，
// 包着 nil 指针的非 nil 接口会让那条判空**整片失效**（回包念了一句路径而目录里没档案）。
func TestSinkNilReturnsNilInterface(t *testing.T) {
	if Sink(nil) != nil {
		t.Fatal("Sink(nil) 返回的不是 nil 接口：tplimport 里 `sink != nil` 那几处判空全部失效")
	}
	// 夹具守卫：上面那条判据靠的是 Go 的接口语义（非 nil 接口值 ≠ nil，哪怕里面是 nil 指针）。
	// 要是哪天这一枚直接返回了 *sink 而不是接口，这条对照会红——它一红就说明上一条判据没在防护任何东西。
	var boxed tplimport.SessionSink = &sink{}
	if boxed == nil {
		t.Fatal("对照夹具退化：包着 nil 指针的接口竟等于 nil，上一条判空根本没有防护")
	}
	bindWork(t)
	s, err := Open("接得上", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if Sink(s) == nil {
		t.Error("有会话时 Sink 返回了 nil 接口：这一趟的档案一个字节都不会落盘")
	}
}

// TestSinkTurnLandsEveryField 逐字段落盘，且 Phase/Role 原样进档案（不另造一套名字）。
//
// 三步各自走一遍而不是只走一步：适配器逐字段搬运，漏掉哪一步的 Phase 只在盘上表现为
// 「档案里没有那一步」，读的人无法区分「那一步没问模型」与「上报被丢了」。
func TestSinkTurnLandsEveryField(t *testing.T) {
	bindWork(t)
	s, err := Open("逐轮", "gpt-x", "")
	if err != nil {
		t.Fatal(err)
	}
	k := Sink(s)
	k.Turn(tplimport.Turn{Index: 0, Phase: tplimport.PhaseConvert, Role: tplimport.RoleAssistant,
		Name: "emit_html", Text: `{"html":"<p>底稿</p>"}`,
		Usage: tplimport.Usage{Prompt: 900, Completion: 40, Total: 940}})
	k.Turn(tplimport.Turn{Index: 1, Phase: tplimport.PhaseRename, Role: tplimport.RoleTool,
		Name: "emit_names", Text: "不合格：字段名重了"})
	k.Turn(tplimport.Turn{Index: 2, Phase: tplimport.PhaseImport, Role: tplimport.RoleAssistant,
		Text: "这一轮只写了正文，没调工具"})

	rec := readRecord(t, s.Dir()) // 还没 Close：现场必须在追加的那一刻就在盘上
	if len(rec.Rounds) != 3 {
		t.Fatalf("盘上有 %d 轮，想要 3", len(rec.Rounds))
	}
	wantPhases := []string{tplimport.PhaseConvert, tplimport.PhaseRename, tplimport.PhaseImport}
	wantRoles := []string{tplimport.RoleAssistant, tplimport.RoleTool, tplimport.RoleAssistant}
	for i, r := range rec.Rounds {
		if r.Index != i {
			t.Errorf("第 %d 条 Index=%d：适配器把轮次弄丢了", i, r.Index)
		}
		if r.Phase != wantPhases[i] {
			t.Errorf("第 %d 条 Phase=%q，想要原样的 %q", i, r.Phase, wantPhases[i])
		}
		if r.Role != wantRoles[i] {
			t.Errorf("第 %d 条 Role=%q，想要原样的 %q", i, r.Role, wantRoles[i])
		}
	}
	if rec.Rounds[0].Name != "emit_html" || rec.Rounds[0].Text != `{"html":"<p>底稿</p>"}` {
		t.Errorf("第一轮的 Name/Text 没原样落盘：%+v", rec.Rounds[0])
	}
	if rec.Rounds[2].Name != "" {
		t.Errorf("没调工具那一轮的 Name=%q，想要空串：读的人会被引去看一颗不存在的工具", rec.Rounds[2].Name)
	}
	if rec.Rounds[0].Usage != (Usage{Prompt: 900, Completion: 40, Total: 940}) {
		t.Errorf("token 读数没搬过来：%+v", rec.Rounds[0].Usage)
	}
	if rec.Rounds[1].Usage != (Usage{}) {
		t.Errorf("tool 那半条凭空有了读数：%+v", rec.Rounds[1].Usage)
	}
}

// TestSinkTurnKeepsSessionsTruncation 超长正文由 Session 裁掉并如实标出：适配器不许绕过它。
//
// 绕过的方式很自然——把 Turn.Text 直接写进 JSON。所以这里量的不是「有没有裁」，
// 而是**裁过的痕迹还在不在**（Truncated 与上限那两枚都得由本包给）。
func TestSinkTurnKeepsSessionsTruncation(t *testing.T) {
	bindWork(t)
	s, err := Open("裁切", "", "")
	if err != nil {
		t.Fatal(err)
	}
	Sink(s).Turn(tplimport.Turn{Index: 0, Phase: tplimport.PhaseImport, Role: tplimport.RoleAssistant,
		Text: strings.Repeat("模板", MaxFieldChars)})
	rec := readRecord(t, s.Dir())
	r := rec.Rounds[0]
	if got := len([]rune(r.Text)); got != MaxFieldChars {
		t.Errorf("经适配器写入的那一轮 Text 有 %d 个字，想要裁到 %d", got, MaxFieldChars)
	}
	if !r.Truncated {
		t.Error("裁过却没标 Truncated：读档案的人会拿它当模型交的全部")
	}
	_ = s.Close()
}

// TestSinkTurnBackfillsUsageTotal 服务端没回 total 时补成 prompt+completion，回了就照原样。
//
// 两条一起测：只有第一条会漏判「适配器自己算了个总数」那一支——补账的规矩只在本包那一层。
func TestSinkTurnBackfillsUsageTotal(t *testing.T) {
	bindWork(t)
	s, err := Open("补账", "", "")
	if err != nil {
		t.Fatal(err)
	}
	k := Sink(s)
	k.Turn(tplimport.Turn{Index: 0, Phase: tplimport.PhaseImport, Role: tplimport.RoleAssistant,
		Usage: tplimport.Usage{Prompt: 700, Completion: 30}})
	k.Turn(tplimport.Turn{Index: 1, Phase: tplimport.PhaseImport, Role: tplimport.RoleAssistant,
		Usage: tplimport.Usage{Prompt: 700, Completion: 30, Total: 800}})
	rec := readRecord(t, s.Dir())
	if rec.Rounds[0].Usage.Total != 730 {
		t.Errorf("没回 total 那一轮 Total=%d，想要补成 730", rec.Rounds[0].Usage.Total)
	}
	if rec.Rounds[1].Usage.Total != 800 {
		t.Errorf("回了 total 那一轮被改成 %d：服务端给的数不该被本地重算盖掉", rec.Rounds[1].Usage.Total)
	}
	_ = s.Close()
}

// TestSinkArtifactWritesFileAndPointer 产物真落在那棵目录里，且档案里那三项量得出来。
//
// sha1 在本例独立重算：拿本包的算法比自己等于没比（档案说存了这份、盘上那份是不是那份）。
func TestSinkArtifactWritesFileAndPointer(t *testing.T) {
	bindWork(t)
	s, err := Open("底稿", "", "")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("<html>{{.标题}}</html>")
	Sink(s).Artifact(tplimport.ArtifactDraft, "draft.html", body)

	onDisk, err := os.ReadFile(filepath.Join(s.Dir(), "draft.html"))
	if err != nil || string(onDisk) != string(body) {
		t.Fatalf("底稿没原样落盘（err=%v，读了 %d 字节）", err, len(onDisk))
	}
	rec := readRecord(t, s.Dir())
	if len(rec.Files) != 1 {
		t.Fatalf("档案里记了 %d 枚文件，想要 1", len(rec.Files))
	}
	want := hex.EncodeToString(func() []byte { h := sha1.Sum(body); return h[:] }())
	f := rec.Files[0]
	if f.Kind != tplimport.ArtifactDraft || f.Path != "draft.html" ||
		f.Bytes != int64(len(body)) || f.SHA1 != want {
		t.Errorf("文件指针不对：%+v（想要 sha1=%s bytes=%d）", f, want, len(body))
	}
	_ = s.Close()
}

// TestSinkArtifactLandsUnderSubdir pages/ 那几枚由 kind 与相对路径一起定：目录真建出来、
// 档案里记的是正斜杠相对路径（档案给人读，反斜杠在别的机器上就没法照着找）。
func TestSinkArtifactLandsUnderSubdir(t *testing.T) {
	bindWork(t)
	s, err := Open("页图", "", "")
	if err != nil {
		t.Fatal(err)
	}
	png := []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 3}
	Sink(s).Artifact(tplimport.ArtifactPage, "pages/page-2.png", png)
	if !common.Exists(filepath.Join(s.Dir(), "pages", "page-2.png")) {
		t.Error("pages/ 那一枚没建到会话目录里")
	}
	if rec := readRecord(t, s.Dir()); rec.Files[0].Path != "pages/page-2.png" {
		t.Errorf("档案里 Path=%q，想要 pages/page-2.png", rec.Files[0].Path)
	}
	_ = s.Close()
}
