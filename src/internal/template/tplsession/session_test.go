package tplsession

// session_test.go：档案这一层的六件事——落在圈内、名字净化、成功删／失败留、
// 每次追加立刻落盘、正文截断如实标出、文件指针带得起指纹的 sha1。
//
// 每枚用例自己 BindWorkRoot 一次（而不是写完再还原）：common 那侧的绑定是进程级的，
// 导出的 API 里**没有**「解绑」这一枚，留着上一枚用例的绑定走下一条才是错的形状。

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
)

// bindWork 把公共工作目录绑到一枚新夹具根上，返回那个数据根。
func bindWork(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if _, err := common.BindWorkRoot(root); err != nil {
		t.Fatalf("绑定公共工作目录失败：%v", err)
	}
	return root
}

// readRecord 从盘上读回档案（**不**走 Session 的内存副本）：这一层的承诺是盘上那份，
// 读内存等于什么都没验。
func readRecord(t *testing.T, dir string) Record {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		t.Fatalf("读回档案失败：%v", err)
	}
	var rec Record
	if err := json.Unmarshal(body, &rec); err != nil {
		t.Fatalf("档案不是合法 JSON：%v\n%s", err, body)
	}
	return rec
}

// TestOpenPutsArchiveInsideWorkCircle 建目录的那一刻就要落进沙箱第 2 圈，且骨架完整可读。
//
// 断言次序是有意的：先判「在圈内」再判内容——路径错了，后面每一条都只是在描述一枚野目录。
func TestOpenPutsArchiveInsideWorkCircle(t *testing.T) {
	root := bindWork(t)
	s, err := Open("我的模板", "gpt-x", "说明书第一版")
	if err != nil {
		t.Fatalf("Open 报死了：%v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if !common.IsWithin(common.WorkDirOf(root), s.Dir()) {
		t.Errorf("会话目录 %q 不在 work 圈 %q 里面（沙箱只认那一圈）", s.Dir(), common.WorkDirOf(root))
	}
	rec := readRecord(t, s.Dir())
	if rec.Status != StatusRunning {
		t.Errorf("刚建好的档案 Status=%q，想要 %q", rec.Status, StatusRunning)
	}
	if rec.Name != "我的模板" || rec.ID != s.ID() || rec.Scratch != s.Dir() {
		t.Errorf("骨架三项不对：Name=%q ID=%q Scratch=%q", rec.Name, rec.ID, rec.Scratch)
	}
	if rec.Spec != "说明书第一版" || rec.Model != "gpt-x" {
		t.Errorf("说明书/模型没记进档案：Spec=%q Model=%q", rec.Spec, rec.Model)
	}
	if rec.StartedAt == "" {
		t.Error("StartedAt 是空的：档案里的时间戳没了就没法跟日志对表")
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "session.json.tmp")); !os.IsNotExist(err) {
		t.Errorf("改名那一步没把 session.json.tmp 带走（err=%v）：盘上留着伴生文件就是原子写没走完", err)
	}
}

// TestOpenSanitizesNamesThatAreNotOneSegment 会话名是用户自己填的：带分隔符、超长、空白
// 都必须**修好继续**，而不是让一次上传因为名字报死（辨识本来由 id 负责）。
func TestOpenSanitizesNamesThatAreNotOneSegment(t *testing.T) {
	bindWork(t)
	cases := []struct {
		raw  string
		want string
	}{
		{"a/b", "a_b"},
		{"a\\b", "a_b"},
		{"   ", "session"},
		{"简历 报告", "简历 报告"},
		{strings.Repeat("长", maxNameRunes+40), strings.Repeat("长", maxNameRunes)},
	}
	for _, c := range cases {
		s, err := Open(c.raw, "", "")
		if err != nil {
			t.Errorf("名字 %q 让 Open 报死了：%v", c.raw, err)
			continue
		}
		if s.rec.Name != c.want {
			t.Errorf("名字 %q 净化成 %q，想要 %q", c.raw, s.rec.Name, c.want)
		}
		if strings.ContainsAny(filepath.Base(s.Dir()), `/\`) {
			t.Errorf("目录名 %q 里还带着分隔符", filepath.Base(s.Dir()))
		}
		_ = s.Close()
	}
}

// TestCloseKeepsArchiveOnFailure 失败那趟：档案必须留在盘上、终态与原因都写进去。
// 这是「失败保留待清扫」那条裁定的正面判据。
func TestCloseKeepsArchiveOnFailure(t *testing.T) {
	bindWork(t)
	s, err := Open("现场", "", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := s.Dir()
	s.NoteFailure("整理模板失败：最后一轮的合格清单在这里")
	if err := s.Close(); err != nil {
		t.Fatalf("Close 报错：%v", err)
	}
	if !common.Exists(dir) {
		t.Fatal("失败那一趟的目录被删了：用户手上就只剩一行回包文案")
	}
	rec := readRecord(t, dir)
	if rec.Status != StatusFailed {
		t.Errorf("Status=%q，想要 %q", rec.Status, StatusFailed)
	}
	if rec.Error != "整理模板失败：最后一轮的合格清单在这里" {
		t.Errorf("失败原因没原样进档案：%q", rec.Error)
	}
	if rec.EndedAt == "" {
		t.Error("EndedAt 空着：这一趟死了多久没人说得清")
	}
}

// TestCloseWithoutReasonStaysHonest 没记过原因的失败也要有个说法：Error 空而 Status=failed
// 会让读档案的人分不清「handler 忘了记」与「本来就没有原因」。
func TestCloseWithoutReasonStaysHonest(t *testing.T) {
	bindWork(t)
	s, err := Open("断了", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := readRecord(t, s.Dir()); rec.Error == "" {
		t.Error("失败却没留下任何原因文案")
	}
}

// TestCloseDeletesOnSuccess 成功即删：整棵目录（含档案）都不许留。
func TestCloseDeletesOnSuccess(t *testing.T) {
	bindWork(t)
	s, err := Open("成了", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteArtifact("draft", "draft.html", []byte("<html>{{.标题}}</html>")); err != nil {
		t.Fatal(err)
	}
	dir := s.Dir()
	s.MarkDone()
	if err := s.Close(); err != nil {
		t.Fatalf("Close 报错：%v", err)
	}
	if common.Exists(dir) {
		t.Errorf("成功那一趟的目录还留着 %s：成功即删这条口径破了，盘上会堆满没人看的档案", dir)
	}
}

// TestAppendRoundLandsBeforeClose 追加一轮之后**立刻**去读盘：只在 Close 写文件的话这一条就红，
// 而崩溃那一趟最需要现场。
func TestAppendRoundLandsBeforeClose(t *testing.T) {
	bindWork(t)
	s, err := Open("逐轮", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.AppendRound(Round{Index: 0, Phase: "convert", Role: "assistant", Name: "emit_html", Text: "第一轮交的正文"})
	s.AppendRound(Round{Index: 1, Phase: "convert", Role: "tool", Text: "不合格：少一个 {{end}}"})
	rec := readRecord(t, s.Dir()) // 还没 Close
	if len(rec.Rounds) != 2 {
		t.Fatalf("盘上有 %d 轮，想要 2（追加没立刻落盘？）", len(rec.Rounds))
	}
	if rec.Rounds[0].Text != "第一轮交的正文" || rec.Rounds[1].Role != "tool" {
		t.Errorf("逐轮内容对不上：%+v", rec.Rounds)
	}
	_ = s.Close()
}

// TestAppendRoundTruncatesAndFlags 超上限就裁，且必须**如实标出来**：
// 不标 Truncated 的档案会让人以为那就是模型交的全部。
func TestAppendRoundTruncatesAndFlags(t *testing.T) {
	bindWork(t)
	s, err := Open("裁切", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.AppendRound(Round{Index: 0, Phase: "import", Role: "assistant", Text: strings.Repeat("字", MaxFieldChars+10)})
	s.AppendRound(Round{Index: 1, Phase: "import", Role: "assistant", Text: strings.Repeat("字", MaxFieldChars)})
	rec := readRecord(t, s.Dir())
	if got := len([]rune(rec.Rounds[0].Text)); got != MaxFieldChars {
		t.Errorf("第一轮的 Text 有 %d 个字，想要裁到 %d", got, MaxFieldChars)
	}
	if !rec.Rounds[0].Truncated {
		t.Error("裁过却没标 Truncated：读档案的人会拿它当全文")
	}
	if rec.Rounds[1].Truncated {
		t.Error("刚好顶满上限的那一条被误标成裁过")
	}
	_ = s.Close()
}

// TestAppendRoundFillsUsageTotal 服务端没回 total 时由本包补齐：
// 这三个数全仓只有这一层会记（那条循环不写 node_runs），空一个就永久丢了。
func TestAppendRoundFillsUsageTotal(t *testing.T) {
	bindWork(t)
	s, err := Open("账", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.AppendRound(Round{Index: 0, Phase: "import", Role: "assistant", Usage: Usage{Prompt: 700, Completion: 30}})
	rec := readRecord(t, s.Dir())
	if rec.Rounds[0].Usage.Total != 730 {
		t.Errorf("Total=%d，想要补成 700+30=730", rec.Rounds[0].Usage.Total)
	}
	_ = s.Close()
}

// TestWriteArtifactRecordsFingerprint 文件真落盘，且档案里那三项（字节数/sha1/相对路径）量得出来。
// sha1 在测里独立重算：拿包里的算法比自己等于没比。
func TestWriteArtifactRecordsFingerprint(t *testing.T) {
	bindWork(t)
	s, err := Open("底稿", "", "")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("<html>一整份底稿</html>")
	if _, err := s.WriteArtifact("draft", "draft.html", body); err != nil {
		t.Fatalf("WriteArtifact 报错：%v", err)
	}
	if _, err := s.WriteArtifact("page", "pages/page-1.png", []byte{0x89, 'P', 'N', 'G'}); err != nil {
		t.Fatalf("子目录那一枚报错：%v", err)
	}
	onDisk, err := os.ReadFile(filepath.Join(s.Dir(), "draft.html"))
	if err != nil || string(onDisk) != string(body) {
		t.Errorf("底稿没原样落盘（err=%v，读了 %d 字节）", err, len(onDisk))
	}
	if !common.Exists(filepath.Join(s.Dir(), "pages", "page-1.png")) {
		t.Error("pages/ 子目录那一枚没建出来")
	}
	rec := readRecord(t, s.Dir())
	if len(rec.Files) != 2 {
		t.Fatalf("档案里记了 %d 枚文件，想要 2", len(rec.Files))
	}
	want := hex.EncodeToString(func() []byte { h := sha1.Sum(body); return h[:] }())
	f := rec.Files[0]
	if f.Kind != "draft" || f.Path != "draft.html" || f.Bytes != int64(len(body)) || f.SHA1 != want {
		t.Errorf("文件指针不对：%+v（想要 sha1=%s bytes=%d）", f, want, len(body))
	}
	if rec.Files[1].Path != "pages/page-1.png" {
		t.Errorf("子目录那枚的 Path=%q，想要相对会话目录的 pages/page-1.png", rec.Files[1].Path)
	}
	_ = s.Close()
}

// TestSetToolsAndLimitsLand 两枚旋钮必须同批生效并落盘：档案里写的是**当时真生效的**那一组。
func TestSetToolsAndLimitsLand(t *testing.T) {
	bindWork(t)
	s, err := Open("旋钮", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetTools([]string{"read_file", "list_dir"})
	s.SetLimits(2, 8)
	rec := readRecord(t, s.Dir())
	if strings.Join(rec.Tools, ",") != "read_file,list_dir" {
		t.Errorf("Tools=%v", rec.Tools)
	}
	if rec.Limits.MaxRepair != 2 || rec.Limits.MaxToolRounds != 8 {
		t.Errorf("Limits=%+v，想要 {2,8}", rec.Limits)
	}
	_ = s.Close()
}

// TestNilSessionIsSafe 这一层的定位是「可缺席」：留痕没建起来时 handler 拿的是 nil，
// 每个方法都必须吞得下，而不是让一次上传因为没档案而 panic。
func TestNilSessionIsSafe(t *testing.T) {
	var s *Session
	if s.Dir() != "" || s.ID() != "" || s.ScratchHint() != "" {
		t.Error("nil 会话的三个读数不该有值")
	}
	s.AppendRound(Round{})
	s.SetTools(nil)
	s.SetLimits(1, 1)
	s.NoteFailure("x")
	s.MarkDone()
	if _, err := s.WriteArtifact("draft", "draft.html", []byte("x")); err != nil {
		t.Errorf("nil 会话写文件回了错误：%v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("nil 会话 Close 回了错误：%v", err)
	}
}

// TestScratchHintOnlyWhenThereIsAnArchive 有档案才念那一句：nil 时硬凑一句路径就是假话。
func TestScratchHintOnlyWhenThereIsAnArchive(t *testing.T) {
	bindWork(t)
	s, err := Open("回执", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	hint := s.ScratchHint()
	if !strings.Contains(hint, s.Dir()) {
		t.Errorf("hint 里没有那枚目录路径：%q——失败保留兑现不了，因为没人找得到它", hint)
	}
	if !strings.Contains(hint, "自动清") {
		t.Errorf("hint 里没说这棵目录会被清：%q——留着它不等于永久存着", hint)
	}
}
