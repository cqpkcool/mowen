package buildmessage

// 片段排序：样板文本的复读不许压过真正回答提问的那一行。
//
// 这一条是在跑 agent/impl 的 12 轮失忆回归时抓出来的：文档召回到位（第 1 次工具调用排 Top1），
// 但**片段里没有用户问的那个端口号**。原因是旧排序只比「窗口内 term 命中总次数」，
// 而真实终端输出的尾部是成排复读的堆栈——每行都子串含 "redis"，40 行就是 40 次；
// 同一篇里那行 `[error] 目标地址 127.0.0.1:6379，端口 6379` 只算 4 次，于是永远排不过堆栈。
// 现有用例证不到它：TestRecall_PrunedContentIsRetrievable 的填充文本是 "[runner] case ok"，
// 一个提问词都不含，所以「总次数」排序在那份数据上恰好是对的。
//
// 判据换成「覆盖几种不同的提问词」为主、总次数为辅：同一种词复读一百次仍只算一种。
// 反面同样要钉住——不能因此变成「凡长窗都排不过短窗」，所以第二个用例问的就是堆栈本身。

import (
	"fmt"
	"strings"
	"testing"
)

// boilerplateLog 复刻真实终端输出的形状：**前**一大段无提问词的填充进度行、**中间**一句真话、
// **后**一整排复读的堆栈。三段顺序不能换 —— 本用例钉的就是窗口竞争，把 error 行挪到开头
// 会让「含它的窗」同时含一堆堆栈、命中总数反超，于是这份夹具证不出任何东西。
// （首次写这把夹具时就踩过：error 放在第 60 个字符处，旧排序照样绿，白锁一场。）
func boilerplateLog(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("> vitest run\n")
	i := 0
	for len([]rune(b.String())) < 3000 {
		i++
		b.WriteString("[runner] 执行测试用例 case-")
		b.WriteString(fmt.Sprintf("%04d", i))
		b.WriteString(" … 通过\n")
	}
	b.WriteString("\n[error] 测试报错汇总：连接 Redis 失败\n")
	b.WriteString("[error] 目标地址 127.0.0.1:6379，端口 6379\n")
	b.WriteString("FATAL ECONNREFUSED 连接被对端拒绝\n")
	i = 0
	for len([]rune(b.String())) < 6000 {
		i++
		b.WriteString("[stack]   at RedisClient.connect (node_modules/redis/index.js:")
		b.WriteString(fmt.Sprintf("%04d", i))
		b.WriteString(")\n")
	}
	return b.String()
}

// TestRecall_BoilerplateRepetitionDoesNotOutrankAnswer 提问里有四种词都落在那一行 error 上，
// 而堆栈只含其中一种却复读几十遍 —— 片段必须给出 error 那一行。
func TestRecall_BoilerplateRepetitionDoesNotOutrankAnswer(t *testing.T) {
	full := boilerplateLog(t)
	docs := []ArchiveDoc{{
		Seq: 1, ToolName: "run_terminal_cmd", Content: full,
		Size: len([]rune(full)), IsError: true,
	}}
	hits := Recall(IndexArchive(docs),
		"刚才那个终端报错的端口是多少？把 Redis 的地址也一起给我。", "",
		RecallOption{MaxItems: 3})
	if len(hits) == 0 {
		t.Fatalf("未召回任何文档")
	}
	joined := strings.Join(hits[0].Snippets, "\n")
	if !strings.Contains(joined, "127.0.0.1:6379") {
		t.Fatalf("片段里没有用户问的那个地址端口——样板复读把回答行挤掉了。片段=\n%s", joined)
	}
	// 仍然是「片段」而不是整篇回填
	if n := len([]rune(joined)); n > 2400 {
		t.Fatalf("片段体量 %d 已经接近整篇（%d），等于没裁剪", n, len([]rune(full)))
	}
}

// TestRecall_StillSurfacesStackWhenThatIsTheQuestion 反向对照：问的就是堆栈时，
// 长窗照样要回来。钉住「按词种数排序」不会退化成「一律偏向信息密的小段」。
func TestRecall_StillSurfacesStackWhenThatIsTheQuestion(t *testing.T) {
	full := boilerplateLog(t)
	docs := []ArchiveDoc{{
		Seq: 1, ToolName: "run_terminal_cmd", Content: full,
		Size: len([]rune(full)), IsError: true,
	}}
	hits := Recall(IndexArchive(docs),
		"RedisClient 的调用栈出现在哪个文件的哪一行？", "",
		RecallOption{MaxItems: 3})
	if len(hits) == 0 {
		t.Fatalf("未召回任何文档")
	}
	joined := strings.Join(hits[0].Snippets, "\n")
	if !strings.Contains(joined, "node_modules/redis/index.js") {
		t.Fatalf("问堆栈却没回堆栈，说明排序被改成了只顾词种数、不管提问真正指向的文本。片段=\n%s", joined)
	}
}
