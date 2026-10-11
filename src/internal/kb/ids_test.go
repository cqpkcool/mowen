package kb

import (
	"crypto/sha1"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 本文件锁 ids.go 那三条「错了不报错、只是数据对不上」的不变量：
// 确定性（重灌落进同一批点 id）、不撞（拼接不产生跨界歧义）、形状被 Qdrant 接受（UUID v4）。

func TestIDsAreDeterministicAndScoped(t *testing.T) {
	if got, want := BaseID("w1", "文档库"), BaseID("w1", "文档库"); got != want {
		t.Errorf("BaseID 不稳定：%s vs %s", got, want)
	}
	if BaseID("w1", "a") == BaseID("w2", "a") {
		t.Error("不同 worker 的同名库撞在同一个 id：一个 worker 改名会顶掉另一个的库")
	}
	if BaseID("w1", "a") == BaseID("w1", "b") {
		t.Error("同 worker 下两个不同库名撞 id")
	}
	if !strings.HasPrefix(BaseID("w1", "a"), "kb-") || !strings.HasPrefix(DocID("kb1", "/x"), "d-") {
		t.Errorf("id 前缀丢了：台账与日志里靠前缀分辨哪一层，%s / %s", BaseID("w1", "a"), DocID("kb1", "/x"))
	}
	if len(BaseID("w1", "a")) != 3+16 || len(DocID("kb1", "/x")) != 2+16 {
		t.Errorf("id 摘要长度变了（%d/%d），会连带影响点 id 的推导", len(BaseID("w1", "a")), len(DocID("kb1", "/x")))
	}
}

// TestIDsJoinKeyIsPrefixFree ("ab","c") 与 ("a","bc") 必须给出不同 id。
//
// 这一格防的是把 joinKey 的分隔符换成 ""（或任何会出现在路径里的字符）：
// 拼接有歧义时两个不同的库/文件会静默共享同一份台账行，症状是「删掉一个，另一个也没了」。
func TestIDsJoinKeyIsPrefixFree(t *testing.T) {
	if BaseID("ab", "c") == BaseID("a", "bc") {
		t.Error("BaseID 拼接有歧义：(\"ab\",\"c\") 与 (\"a\",\"bc\") 撞车")
	}
	if DocID("kb-1", "ab/c") == DocID("kb-1x", "b/c") {
		t.Error("DocID 拼接有歧义：kb 后缀与路径首字连成同一条 key")
	}
	if PointID("kb1", "d1", 11) == PointID("kb1", "d11", 1) {
		t.Error("PointID 拼接有歧义：docID 与块序号连成同一条 key，重灌会互相覆盖")
	}
}

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// TestPointIDIsQdrantAccepted 点 id 必须是 Qdrant 认的 UUID 形状（version=4、variant=10）。
//
// 只测形状不测「随机性」：这一族 id 的意义恰恰是稳定。
func TestPointIDIsQdrantAccepted(t *testing.T) {
	for _, idx := range []int{0, 1, 42, -1} {
		id := PointID("kb-abc", "d-def", idx)
		if !uuidV4.MatchString(id) {
			t.Fatalf("PointID(%d) = %s，不是 UUID v4 形状（Qdrant 会整批拒收）", idx, id)
		}
	}
	if PointID("kb", "d", 3) != PointID("kb", "d", 3) {
		t.Error("同一块两次推出不同点 id：重灌会翻倍而不是覆盖")
	}
	if PointID("kb", "d", 3) == PointID("kb", "d", 4) {
		t.Error("相邻两块撞同一个点 id：后写的块静默吃掉前一块")
	}
}

// TestDefaultBaseNameIsTheFolderIdentity 库名留空时叫「那份目录本身」，而这条账的成立条件
// 全在归一那一步：D:\docs、D:/docs、D:/docs/ 必须是同一个名字，否则换个分隔符就另起一条台账、
// 向量库里躺着两份同样的料，而剪枝只看得见其中一份。
//
// 反过来两份不同目录必须各有一条账：这正是「一把固定的缺省词」那版设计的静默抹数据形状
// （后灌那次把先灌的文档当成「磁盘上已消失」剪掉），所以它是一条正向判据而不是风格问题。
func TestDefaultBaseNameIsTheFolderIdentity(t *testing.T) {
	dir := t.TempDir()
	canon := DefaultBaseName(dir)
	if !filepath.IsAbs(canon) {
		t.Errorf("缺省库名不是绝对路径：%q（相对写法换个 cwd 就变成另一条账）", canon)
	}
	if strings.Contains(canon, `\`) {
		t.Errorf("缺省库名里还留着原生分隔符：%q", canon)
	}
	if strings.HasSuffix(canon, "/") {
		t.Errorf("缺省库名带尾斜杠：%q（多一个斜杠就是另一条台账）", canon)
	}
	// 同一份目录的几种写法 → 同一个名字。清单里每一项都是「用户真会那么填」的形状。
	for _, variant := range []string{dir, canon, canon + "/", canon + string(filepath.Separator), "  " + canon + "  "} {
		if got := DefaultBaseName(variant); got != canon {
			t.Errorf("写法 %q 推出 %q，与规范名 %q 不是同一条账", variant, got, canon)
		}
	}
	// 幂等：这个名字还会被再喂回自己一次（面板回填、台账复读），第二遍不许变形。
	if DefaultBaseName(canon) != canon {
		t.Errorf("名字不幂等：%q → %q", canon, DefaultBaseName(canon))
	}

	other := t.TempDir()
	if DefaultBaseName(other) == canon {
		t.Fatal("两份不同的目录共用一个缺省名：后灌那次会把先灌的文档剪掉")
	}
	if BaseID("w1", DefaultBaseName(other)) == BaseID("w1", canon) {
		t.Fatal("两份目录的库 id 撞车：台账与向量库会互相顶掉")
	}
	// 同一目录的两种写法必须落进同一个库 id——这才是「一条账」的最终判据，
	// 名字相等只是它的中间形状。
	if BaseID("w1", DefaultBaseName(canon+"/")) != BaseID("w1", canon) {
		t.Error("目录写法不同就换了库 id：同一份料会攒出多条台账")
	}

	for _, blank := range []string{"", "   ", "\t\n"} {
		if got := DefaultBaseName(blank); got != "" {
			t.Errorf("空白输入 %q 推出 %q，期望空串（调用方按「拿不到目录」报错，不能让名字悄悄落成别处）", blank, got)
		}
	}

	// 相对写法按进程 cwd 展开，与 ingest 那头的 resolveDir 同一口径：
	// 两头绝对化不一致时，库里存的源路径与台账上的库名会指到两个地方。
	rel := "知识库/子目录"
	if got := DefaultBaseName(rel); !filepath.IsAbs(got) || !strings.HasSuffix(got, "/"+rel) {
		t.Errorf("相对路径 %q 展开成 %q，期望落在 cwd 之下且原样保留末段", rel, got)
	}
}

func TestContentHashMatchesSHA1(t *testing.T) {
	data := []byte("# 标题\n\n正文一段。\n")
	sum := sha1.Sum(data)
	if got, want := ContentHash(data), hex.EncodeToString(sum[:]); got != want {
		t.Errorf("ContentHash 不是 sha1(内容)：%s vs %s —— 增量入库比的就是这份摘要，换算法等于把存量台账全判成「变了」", got, want)
	}
	if ContentHash(data) == ContentHash(append(append([]byte{}, data...), '\n')) {
		t.Error("内容加了一个换行哈希却没变：增量入库会把改动过的文件判成未变")
	}
}
