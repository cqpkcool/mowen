package sheetproc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// 这一族判据的来由（现量，2026-11-04 两枚探针）：
//   - MergeCell 之后，区里除左上角外的格子在**文件里不再留 <c> 记录**（落盘是干净的）；
//     但 GetCellValue 对合并区内任何一格都回左上角的值——那是 excelize 的合并感知读。
//   - ⇒ 合并不是可逆编辑：被盖住的原文真的没了，UnmergeCell 之后那几格是空的（探针实测 B1/A2/B2 全 ""）。
//     所以这条通道对「区里除左上角有内容」的判据是**拒发**，而不是先抄下来再写回。

// mergeFixturePath 现造一份 .xlsx 落到临时目录；fills 里点名的格子才有值。
func mergeFixturePath(t *testing.T, name string, fills map[string]string) string {
	t.Helper()
	f := excelize.NewFile()
	for ref, v := range fills {
		if err := f.SetCellValue("Sheet1", ref, v); err != nil {
			t.Fatalf("夹具写 %s：%v", ref, err)
		}
	}
	p := filepath.Join(t.TempDir(), name)
	if err := f.SaveAs(p); err != nil {
		t.Fatalf("夹具存盘：%v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("夹具收尾：%v", err)
	}
	return p
}

// mergeFixtureMerged 现造一份「A1:B2 已经合并、A1 有值」的 .xlsx（重叠与拆合那几格的夹具）。
func mergeFixtureMerged(t *testing.T, name string) string {
	t.Helper()
	p := mergeFixturePath(t, name, map[string]string{"A1": "标题"})
	f, err := excelize.OpenFile(p)
	if err != nil {
		t.Fatalf("开夹具：%v", err)
	}
	defer f.Close()
	if err := f.MergeCell("Sheet1", "A1", "B2"); err != nil {
		t.Fatalf("夹具预合并：%v", err)
	}
	if err := f.Save(); err != nil {
		t.Fatalf("夹具存盘：%v", err)
	}
	return p
}

// mergeSha 文件的短哈希——「拒发时一个字节都没动」这条判据的唯一尺子。
func mergeSha(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 %s：%v", p, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// mergeBoundsAt 重开文件、走本包读数侧现量出合并区（不是 excelize 的 GetMergeCells）。
func mergeBoundsAt(t *testing.T, p string) []mergeBounds {
	t.Helper()
	f, err := excelize.OpenFile(p)
	if err != nil {
		t.Fatalf("重开 %s：%v", p, err)
	}
	defer f.Close()
	return mergeBoundsOf(f, "Sheet1")
}

// mergeValAt 重开文件读一格的值。
func mergeValAt(t *testing.T, p, cell string) string {
	t.Helper()
	f, err := excelize.OpenFile(p)
	if err != nil {
		t.Fatalf("重开 %s：%v", p, err)
	}
	defer f.Close()
	v, err := f.GetCellValue("Sheet1", cell)
	if err != nil {
		t.Fatalf("读 %s：%v", cell, err)
	}
	return v
}

// mergeRefused 断言「这是一条请求侧的拒绝（折 400 那一族）而不是内部错」，并检查错文点名。
func mergeRefused(t *testing.T, err error, wantSubs ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("应当拒发，却回 nil")
	}
	if !errors.Is(err, ErrStyleRejected) {
		t.Fatalf("拒绝必须是 ErrStyleRejected 那一族，收到 %v", err)
	}
	for _, s := range wantSubs {
		if !strings.Contains(err.Error(), s) {
			t.Fatalf("错文没点名 %q：%v", s, err)
		}
	}
}

func TestMergeRegionVisibleToReadSide(t *testing.T) {
	p := mergeFixturePath(t, "a.xlsx", map[string]string{"A1": "标题"})
	rep, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2"}})
	if err != nil {
		t.Fatalf("合并失败：%v", err)
	}
	if len(rep.Applied) != 1 || rep.Applied[0] != "Sheet1!A1:B2" {
		t.Fatalf("回执应是现量形状 Sheet1!A1:B2，收到 %#v", rep.Applied)
	}
	bs := mergeBoundsAt(t, p)
	if len(bs) != 1 || bs[0] != (mergeBounds{c1: 1, r1: 1, c2: 2, r2: 2}) {
		t.Fatalf("读侧认不出这一带：%#v", bs)
	}
	if v := mergeValAt(t, p, "A1"); v != "标题" {
		t.Fatalf("左上角的值没活过合并：%q", v)
	}
}

func TestMergeRefusesFilledCoveredText(t *testing.T) {
	p := mergeFixturePath(t, "b.xlsx", map[string]string{"A1": "标题", "B1": "别的"})
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2"}})
	mergeRefused(t, err, "B1", "丢掉")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("拒发却动了文件：%s → %s", before, got)
	}
	if v := mergeValAt(t, p, "B1"); v != "别的" {
		t.Fatalf("被拒之后 B1 的原文不该变：%q", v)
	}
}

func TestMergeRefusesFilledCoveredNumber(t *testing.T) {
	f := excelize.NewFile()
	if err := f.SetCellValue("Sheet1", "A1", "标题"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("Sheet1", "A2", 7); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "num.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	f.Close()
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2"}})
	mergeRefused(t, err, "A2")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("数值格被拒却动了文件：%s → %s", before, got)
	}
}

func TestMergeRefusesSingleCellAnchor(t *testing.T) {
	p := mergeFixturePath(t, "c.xlsx", map[string]string{"A1": "标题"})
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1"}})
	mergeRefused(t, err, "只有一格")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("单格锚点被拒却动了文件：%s → %s", before, got)
	}
}

func TestMergeNormalizesReversedAndDollarAnchor(t *testing.T) {
	p := mergeFixturePath(t, "d.xlsx", map[string]string{"A1": "标题"})
	rep, err := ApplyMerges(p, []MergeEdit{{Anchor: "Sheet1!$b$2:$A$1"}})
	if err != nil {
		t.Fatalf("反着给还带 $ 与表名的锚点应当归正后成功：%v", err)
	}
	if rep.Applied[0] != "Sheet1!A1:B2" {
		t.Fatalf("锚点没归一到读侧那族形状：%#v", rep.Applied)
	}
	bs := mergeBoundsAt(t, p)
	if len(bs) != 1 || bs[0] != (mergeBounds{c1: 1, r1: 1, c2: 2, r2: 2}) {
		t.Fatalf("归正后的区没落到纸面：%#v", bs)
	}
}

func TestMergeRefusesOverlapWithExistingRegion(t *testing.T) {
	p := mergeFixtureMerged(t, "e.xlsx")
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A2:C3"}})
	mergeRefused(t, err, "A1:B2", "叠")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("重叠被拒却动了文件：%s → %s", before, got)
	}
}

func TestMergeBatchIsAtomicWhenSecondEditRefused(t *testing.T) {
	p := mergeFixturePath(t, "f.xlsx", map[string]string{"D4": "脏"})
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{
		{Anchor: "A1:B2"},
		{Anchor: "C3:D4"},
	})
	mergeRefused(t, err, "D4")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("整批原子性破了：%s → %s", before, got)
	}
	if bs := mergeBoundsAt(t, p); len(bs) != 0 {
		t.Fatalf("第二条被拒时第一条也不许落：%#v", bs)
	}
}

func TestMergeBatchRefusesTwoOverlappingNewRegions(t *testing.T) {
	p := mergeFixturePath(t, "g.xlsx", map[string]string{"A1": "标题"})
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2"}, {Anchor: "B2:C3"}})
	mergeRefused(t, err, "叠")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("同批重叠被拒却动了文件：%s → %s", before, got)
	}
}

func TestMergeUnmergeByInnerCellAnchor(t *testing.T) {
	p := mergeFixtureMerged(t, "h.xlsx")
	if bs := mergeBoundsAt(t, p); len(bs) != 1 {
		t.Fatalf("夹具应当是一片已合并区，收到 %#v", bs)
	}
	if _, err := ApplyMerges(p, []MergeEdit{{Anchor: "B2", Unmerge: true}}); err != nil {
		t.Fatalf("拆合失败：%v", err)
	}
	if bs := mergeBoundsAt(t, p); len(bs) != 0 {
		t.Fatalf("拆完之后读侧还认得出合并区：%#v", bs)
	}
	if v := mergeValAt(t, p, "A1"); v != "标题" {
		t.Fatalf("拆合动了左上角：%q", v)
	}
	// 这条断言钉的是探针量出来的真形状：合并期间被清掉的原文不会在拆回来时复现。
	if v := mergeValAt(t, p, "B1"); v != "" {
		t.Fatalf("拆合后 B1 应是空格（合并不保住被盖住的原文），收到 %q", v)
	}
}

func TestMergeUnmergeRefusesWhenNothingMergedThere(t *testing.T) {
	p := mergeFixturePath(t, "i.xlsx", map[string]string{"A1": "标题"})
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2", Unmerge: true}})
	mergeRefused(t, err, "本来就没有合并区", "无")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("拆合被拒却动了文件：%s → %s", before, got)
	}
}

func TestMergeRefusesLegacyXls(t *testing.T) {
	p := filepath.Join(t.TempDir(), "old.xls")
	if err := os.WriteFile(p, []byte("not a real workbook"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := CanStructure(p)
	mergeRefused(t, err, ".xls", "BIFF8")
	_, aerr := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2"}})
	mergeRefused(t, aerr, "BIFF8")

	txt := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(txt, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ferr := CanStructure(txt)
	mergeRefused(t, ferr, "OOXML")
}

func TestMergeKeepsUntouchedCellStyle(t *testing.T) {
	f := excelize.NewFile()
	if err := f.SetCellValue("Sheet1", "A1", "标题"); err != nil {
		t.Fatal(err)
	}
	id, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellStyle("Sheet1", "E5", "E5", id); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "style.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	f.Close()

	opened, err := excelize.OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	before, err := opened.GetCellStyle("Sheet1", "E5")
	opened.Close()
	if err != nil {
		t.Fatal(err)
	}
	if before == 0 {
		t.Fatalf("夹具里 E5 就没穿上那件衣服（样式号 0），这条断言会空转")
	}
	if _, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:B2"}}); err != nil {
		t.Fatalf("合并失败：%v", err)
	}
	after := func() int {
		g, err := excelize.OpenFile(p)
		if err != nil {
			t.Fatal(err)
		}
		defer g.Close()
		v, err := g.GetCellStyle("Sheet1", "E5")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}()
	if after != before {
		t.Fatalf("合并抹掉了没点名的格子 E5 的样式：%d → %d", before, after)
	}
}

func TestMergeRefusesOversizedRegion(t *testing.T) {
	p := mergeFixturePath(t, "j.xlsx", map[string]string{"A1": "标题"})
	before := mergeSha(t, p)
	_, err := ApplyMerges(p, []MergeEdit{{Anchor: "A1:Z300"}})
	mergeRefused(t, err, "一次最多")
	if got := mergeSha(t, p); got != before {
		t.Fatalf("超大区被拒却动了文件：%s → %s", before, got)
	}
}

func TestMergeRefusesUnparsableAnchorAndMissingSheet(t *testing.T) {
	p := mergeFixturePath(t, "k.xlsx", map[string]string{"A1": "标题"})
	before := mergeSha(t, p)
	for _, e := range []MergeEdit{{Anchor: ""}, {Anchor: "A1:B9X"}, {Anchor: "没这张表!A1:B2"}} {
		_, err := ApplyMerges(p, []MergeEdit{e})
		mergeRefused(t, err)
	}
	if got := mergeSha(t, p); got != before {
		t.Fatalf("坏锚点被拒却动了文件：%s → %s", before, got)
	}
}
