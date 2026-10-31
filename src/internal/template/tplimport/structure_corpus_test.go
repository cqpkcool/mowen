package tplimport

// structure_corpus_test.go：模板化质量的两把**盘上**尺子——判据第 1 本的真实文档那一半
// （TestRealCorpusTemplatizeFidelity：扫盘上四目录的 .docx，每份跑「合成 → 往返 → 起全名 →
// 再往返 → 推 schema」，缺文件明跳不静默）与第 11 本（TestTemplatizeHoldsAnotherDocument：
// A 的模板配 B 的数据必须渲得出、且 B 的每一枚内容字符串都要落进渲染）。
//
// 为什么另开一本：判据的清单住在 structure_quality_test.go（那份文件头列了各本挡哪种失败形状），
// 而这一本量的是「整批真实文档的账面与互用率」，跑起来要读盘、每次普查都往日志里报一行。
// 共用的尺子（plainText 往返、renderPlan、assertLoopShapeMatchesData、assertRenamedStillRoundTrips）
// 仍住在那一本——同一个包，别在这儿重算一遍公式。

import (
	"testing"

	"encoding/json"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/wordproc"
)

// --- 真实文档普查：质量到底如何，账面上报，缺文件就明跳 ---

// qualityCorpusRoots 盘上可普查的 .docx 所在地（与旧夹具同一批；一处不在就跳过那一处）。
var qualityCorpusRoots = []string{
	"D:/dev/gencode/workspace/agent/grok/mowen-go-v/.mowen/workspace/WENDANGGUANLI/test",
	"D:/dev/gencode/workspace/agent/grok/mowen-go-v/e2e/.run",
	"D:/dev/gencode/workspace/agent/grok/mowen-go-v/scratch/fidelity/factory",
	"E:/tool/readme/劳动/交接文档/iot",
}

// corpusItem 一份真文档：文件名 + 产品真正喂给结构层的那份 HTML。
type corpusItem struct {
	name string
	html string
}

// corpusDocs 走一遍 qualityCorpusRoots：docx → wordproc → 抹掉内联图 → 补成完整 HTML。
//
// 喂法与上传路由同输入（source.go 的 wordprocToHTML 就是这两步），所以这一份量的是产品那条链路。
// 必须抹掉内联图：不抹的话账面会把「模板还有 682KB」读成合成没用——那全是 base64 图片字节，
// 而路子上的模板根本没有这些字节。
func corpusDocs(t *testing.T) []corpusItem {
	t.Helper()
	var out []corpusItem
	for _, dir := range qualityCorpusRoots {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".docx") {
				return nil
			}
			if fi, e := d.Info(); e != nil || fi.Size() == 0 {
				return nil
			}
			r, e := wordproc.Default().RenderHTML(p, wspi.RenderOptions{})
			if e != nil || r == nil || strings.TrimSpace(r.HTML) == "" {
				return nil
			}
			out = append(out, corpusItem{filepath.Base(p),
				ensureHTMLDoc(stripInlineImagesFor(r.HTML), "Word 文档")})
			return nil
		})
	}
	return out
}

func TestRealCorpusTemplatizeFidelity(t *testing.T) {
	corpus := corpusDocs(t)
	if len(corpus) == 0 {
		t.Skip("盘上没有可普查的 .docx，跳过真文档质量验证")
	}
	var folded, lost int
	for _, it := range corpus {
		pl, err := Templatize(it.html)
		if err != nil {
			t.Errorf("%s：Templatize 报错 %v", it.name, err)
			continue
		}
		if !pl.Applied {
			t.Logf("%-42s 未合成（章节 %d、版式 %d 种、内容位 %d）",
				it.name, pl.Report.Sections, pl.Report.DistinctRoles, pl.Report.Leaves)
			continue
		}
		folded++
		assertLoopShapeMatchesData(t, pl)
		got := plainText(t, renderPlan(t, pl))
		want := plainText(t, it.html)
		if got != want {
			lost++
			t.Errorf("%s：往返丢了/串了内容（原 %d 字，渲 %d 字）", it.name, len(want), len(got))
		}
		// 真机那一份还要再过一遍「起全名 + 重渲染 + 推 schema」：改名层是唯一动模板字节的hands-on
		// 通道，夹具那份 3 章文档量不出 142 条候选、嵌套三层循环的那份会不会串台。
		assertRenamedStillRoundTrips(t, it.name, pl, want)
		t.Logf("%-42s 章 %d 族 %d(对齐 %d、弃 %d) 可选段 %d 循环 %d(内 %d) 字段 %d 字面 %d 并格 %d 内容位 %d 字节 %d→%d",
			it.name, pl.Report.Sections, pl.Report.Families, pl.Report.Aligned, pl.Report.SkippedNested,
			pl.Report.Segments,
			pl.Report.Loops, pl.Report.Lists, pl.Report.Vars, pl.Report.Literals, pl.Report.Collapsed,
			pl.Report.Leaves, pl.Report.BeforeBytes, pl.Report.AfterBytes)
	}
	t.Logf("普查 %d 份：合成 %d 份，往返不符 %d 份", len(corpus), folded, lost)
	if lost > 0 {
		t.Errorf("%d 份往返不符：闸门必须逐字一致", lost)
	}
}

// shapeOf 这份数据的**键形状**：顶层键排序，数组键带上它那组字段名（不带实例数）。
//
// 两份文档的键形状逐字相同，才谈得上「一份的模板装另一份的数据」；实例数故意不进形状，
// 因为循环的意义就是条数可以变——形状相同而条数不同的那一对，正是这一本要考的题。
func shapeOf(data map[string]any) string {
	var keys []string
	for k, v := range data {
		items, ok := v.([]any)
		if !ok || len(items) == 0 {
			keys = append(keys, k)
			continue
		}
		var fields []string
		if m, ok := items[0].(map[string]any); ok {
			for f := range m {
				fields = append(fields, f)
			}
		}
		sort.Strings(fields)
		keys = append(keys, k+"("+strconv.Itoa(len(fields))+"):"+strings.Join(fields, ","))
	}
	sort.Strings(keys)
	return strings.Join(keys, "|")
}

// dataStrings 数据里出现的全部字符串值（递归进数组与对象）——「B 的内容」就是这一堆。
func dataStrings(v any, out *[]string) {
	switch x := v.(type) {
	case string:
		*out = append(*out, x)
	case []any:
		for _, e := range x {
			dataStrings(e, out)
		}
	case map[string]any:
		for _, e := range x {
			dataStrings(e, out)
		}
	}
}

// TestTemplatizeHoldsAnotherDocument 一份文档抽出的模板，必须装得下另一份同形状文档的数据。
//
// 为什么要有这一本（2026-10-27 用户追问「有没有一直绕着走却没问出口的更深的问题」）：
// 前面十本全在同一份文档内成立 ⇒ 它们量的是**压缩与自洽**（拿抽出的数据渲回原文，一字不少）。
// 可下游只有一个消费者——模型按推出来的 schema 填**新内容**（model_constraint 把 Skeleton()+Roots()
// 写进提示词、template_render 校验后渲染；面板没有第二条填数据的路由，导回 .docx 也不吃这份 HTML）。
// 所以真正的考题是「配上别的数据还渲不渲得出来」，而自洽对它一个字都不保：
// 循环被烘成固定枚数、字段名撞到样板文字、某一位压根没进数据——三种都能过往返判据。
//
// 判法与跳过条件：语料两两配对，只有键形状逐字相同的那一对才是考题（形状不同＝本来就不该互用，
// 只报命中率，不算失败）。是考题时两头都判：① B 的每一枚内容字符串必须出现在渲出的文字里；
// ② 渲染不许报错。缺语料就明跳，与普查同一口径。
func TestTemplatizeHoldsAnotherDocument(t *testing.T) {
	docs := corpusDocs(t)
	if len(docs) < 2 {
		t.Skip("盘上没有两份可普查的 .docx，跨文档判据跑不了")
	}
	type made struct {
		name string
		pl   *Plan
	}
	var built []made
	for _, it := range docs {
		p, err := Templatize(it.html)
		if err != nil {
			t.Errorf("%s：Templatize 报错 %v", it.name, err)
			continue
		}
		if p.Applied {
			built = append(built, made{it.name, p})
		}
	}
	if len(built) < 2 {
		t.Skipf("合成了模板的文档只有 %d 份，凑不出一对", len(built))
	}
	pairs, tried := 0, 0
	for i := range built {
		for j := range built {
			if i != j {
				pairs++
			}
		}
	}
	var bad, skipped []string
	for i := range built {
		for j := range built {
			if i == j {
				continue
			}
			a, b := built[i].pl, built[j].pl
			si, sj := shapeOf(a.Data), shapeOf(b.Data)
			if si != sj {
				continue // 不该互用的两份：不进考题，只算在命中率那半边
			}
			tried++
			blob, err := json.Marshal(b.Data)
			if err != nil {
				t.Fatalf("%s 的数据编不成 JSON：%v", built[j].name, err)
			}
			out, err := render.RenderBytes([]byte(a.Template), "cross", blob)
			if err != nil {
				bad = append(bad, built[i].name+" 吃 "+built[j].name+"：渲染报错 "+err.Error())
				continue
			}
			got := plainText(t, string(out))
			var strs []string
			dataStrings(b.Data, &strs)
			var lost []string
			for _, s := range strs {
				flat := strings.Join(strings.Fields(structNormText(s)), "")
				if len([]rune(flat)) < 2 {
					continue // 单字与空串在哪都算出现，判了只是噪声
				}
				if !strings.Contains(got, flat) {
					lost = append(lost, clipRunes(s, 40))
				}
			}
			if len(lost) > 0 {
				bad = append(bad, built[i].name+" 吃 "+built[j].name+"：那份数据有 "+
					strconv.Itoa(len(lost))+" 位没落进渲染（例如 "+lost[0]+"）")
				continue
			}
			skipped = append(skipped, built[i].name+" ← "+built[j].name)
		}
	}
	t.Logf("合成 %d 份、有向对 %d 对，其中同形状 %d 对（命中率 %d%%），装得下 %d 对",
		len(built), pairs, tried, tried*100/pairs, len(skipped))
	for _, m := range bad {
		t.Errorf("跨文档装不下：%s", m)
	}
	if tried == 0 {
		t.Errorf("语料里 %d 对可比文档没有一对同形状：模板之间一份都互不通用。"+
			"这不是语料问题就不许 Skip——键形状互不通用正是「全量模板化」那个被否掉的形状的读数", pairs)
	}
}
