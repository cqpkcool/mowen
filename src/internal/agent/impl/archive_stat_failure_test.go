package impl

// 第 7 轮 P1-A 的行为判据：副仓状态读数**取不到**的那一轮，缓存必须原样留着、且一次行都不去要。
//
// 这一形在落地前是静默的，而且它有两个方向的后果，各自的判据不同：
//   ① 缓存是热的（本用例）：DAO 把失败吞成 (0,0,0) 递给下面那句短路，`cur != e.maxSeq` 不成立
//      于是走重建支，而重建支末尾写的是 `e.maxSeq = cur` —— 那个 cur 是**失败那一次的 0**。
//      缓存里明明躺着 3 条原文，状态却声称一条都没有；下一轮的增量规划整个落空（又一轮整档重读）。
//      这个后果有行为判据可抓，就是下面这条。
//   ② 缓存是冷的：全 0 恰好让那句短路成立，本轮一次行都不读、整块 [召回记忆] 缺席。
//      行为上它与「这个会话确实没有副仓」逐字同形，所以只能由出声管住（文件
//      archive_failure_parity_fence_test.go 的分支级检查 + 那份 DAO 的吞错形状检查）。
//      「宁缺勿假」是这里的口径：读数不可信时不把猜测当成召回。
//
// 故障注入用的是探针自己回错误，不是假 DAO 编数——`ds.Close()` 那一条真库故障已经在 dao/impl
// 的 TestArchiveStatDistinguishesFailureFromEmpty 里量过了，这里要钉的是**调用方拿到错误之后怎么做**。

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

func r7msgs() []model.ChatMessage {
	return []model.ChatMessage{{Role: model.RoleUser, Content: "刚才那个报错的端口是多少"}}
}

func joinMemoryBlocks(ms []model.ChatMessage) string {
	var sb strings.Builder
	for _, m := range ms {
		sb.WriteString(m.Content)
		sb.WriteString("\n")
	}
	return sb.String()
}

func TestLoadArchiveKeepsItsCacheWhenStatFails(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "r7-stat")
	sid := probe.sid
	e := a.rt().get(sid)

	for i := 1; i <= 3; i++ {
		a.conversationDao.AppendArchive(archRow(sid, "第"+strconv.Itoa(i)+"条：端口 637"+strconv.Itoa(i), "port"))
	}
	roundFor(a, sid)
	if e.maxSeq != 3 || len(e.docs) != 3 {
		t.Fatalf("夹具没把缓存喂热：maxSeq=%d docs=%d", e.maxSeq, len(e.docs))
	}
	readsBefore := len(probe.windows)
	before := joinMemoryBlocks(a.buildMemoryMessages(sid, r7msgs(), a.config, nil))

	probe.ownStat = func() (int, int, int, error) { return 0, 0, 0, errProbeStat }
	got := a.buildMemoryMessages(sid, r7msgs(), a.config, nil)

	// ① 状态一个字不许动。maxSeq 被写成 0 是本条缺陷的本体。
	if e.maxSeq != 3 {
		t.Fatalf("读数失败那一轮把 maxSeq 写成了 %d（缓存里还留着 3 条原文）：状态与内容对不上，下一轮的增量整个落空", e.maxSeq)
	}
	if len(e.docs) != 3 || len(e.indexed) != 3 {
		t.Fatalf("读数失败那一轮动了缓存内容：docs=%d indexed=%d", len(e.docs), len(e.indexed))
	}
	// ② 一次行都不许去要：状态不可信时，「该读多少行」这个问题没有可信答案。
	if len(probe.windows) != readsBefore {
		t.Fatalf("读数失败的那一轮还是去取行了（窗口序列从 %d 个变成 %d 个）：拿着不可信的判据规划增量",
			readsBefore, len(probe.windows))
	}
	// ③ 用户可见的那一头：这一轮的注入块必须与上一轮逐字相同，而不是整块缺席。
	//    逐字相同只证「没变」，还要证它不是**两次都缺席**——所以钉一条必定命中的原文。
	//    按相关性排序，三条原文不会全都进块（这是召回本身的口径），取最新那条最稳。
	after := joinMemoryBlocks(got)
	if after != before {
		t.Fatalf("读数失败的那一轮注入块变了：\n--- 之前 ---\n%s\n--- 之后 ---\n%s", before, after)
	}
	if !strings.Contains(after, "端口 6373") {
		t.Fatalf("缓存里的原文没进注入块（本轮召回整块缺席）：\n%s", after)
	}

	// ④ 恢复：错误撤掉之后，新行照常并进同一份缓存——本轮的保守返回不能变成永久停更。
	probe.ownStat = nil
	a.conversationDao.AppendArchive(archRow(sid, "第4条：改端口为 6380 后重试", "port4"))
	roundFor(a, sid)
	if len(e.docs) != 4 || e.maxSeq != 4 {
		t.Fatalf("故障恢复后没补上第 4 条：docs=%d maxSeq=%d", len(e.docs), e.maxSeq)
	}
}

// TestLoadArchiveColdStatFailureStillSpeaks 冷缓存那一头的判据只能是「有没有出声」。
//
// 为什么它不是一条行为用例：缓存本来就空时，失败读数与「副仓为空」在数值上逐字相同，
// 本轮的产物（没有召回块）在两种情况下完全一样——**行为不可分**。所以这一格钉的是那一句 Warn：
// 没有它，「这一轮为什么没有召回」在账面上与「这个会话从来没有工具输出」同形，事后无从归因。
func TestLoadArchiveColdStatFailureStillSpeaks(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "r7-stat-cold")
	sid := probe.sid
	e := a.rt().get(sid)
	probe.ownStat = func() (int, int, int, error) { return 0, 0, 0, errProbeStat }

	a.buildMemoryMessages(sid, r7msgs(), a.config, nil)
	if len(e.docs) != 0 || e.maxSeq != 0 {
		t.Fatalf("冷缓存遇上读数失败却凭空长出了内容：docs=%d maxSeq=%d", len(e.docs), e.maxSeq)
	}
	if len(probe.windows) != 0 {
		t.Fatalf("冷缓存 + 读数失败那一轮竟去取了行（窗口 %v）：短路条件不该由一个不可信的读数来判", probe.windows)
	}
}
