package impl

// 第 7 轮 P1-A 的形状判据：副仓那份 DAO 里不许有「把 Exec 错误丢给下划线」的裸调。
//
// 问法是本轮换的那个：第 6 轮给「副仓取数失败」立了出声口径（两条读失败都要 Warn、日志带会话 id），
// 但那条口径只管到它当时看见的两处。本轮问「这条口径覆盖整类了吗」，问出两处漏的：
//   ① `ArchiveStat` 把 `ds.Exec` 的错误丢进下划线——漏斗上**第三支**读数，一声不出，
//      且失败时的 (0,0,0) 与「这个会话确实没有副仓」在接口上长得一模一样；
//   ② `enforceArchiveBytes` 的淘汰失败直接 `return`——而它隔壁 `archiveToolOutput` 里
//      同样调 `PruneArchiveBefore` 的那一支是有 `log.Error` 的。同一个动作，两种出声口径。
//
// 后果都是「用户可见但账面无痕」那一形：① 那一轮没有 [召回记忆] 块（模型看不到本该召回的工具原文），
// 日志里一个字都没有；② 体量上限长期落空，会话一直超着预算、每轮白挨一条失败的 DELETE，同样一个字都没有。
//
// 这条为什么只能静态判：要复现「读数取不到」得让 SQLite 在持锁的单连接上恰好失败，
// 那种夹具本身就是不确定源（task_store_visible_fence_test.go 里记的是同一个理由）。
// 尺子用现成的那把（同包的 `silentTaskExec` + `stripLineComments`）——它此前只管 `task_store.go`
// 一个文件，所以副仓这一支的吞错从没红过；本轮把覆盖面扩到本族这份文件，而不是另写一把松紧未知的。

import (
	"os"
	"strings"
	"testing"
)

func readArchiveDao(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("conversation_dao_archive.go")
	if err != nil {
		t.Fatalf("读源码失败：%v", err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// TestFence_ArchiveDaoHasNoSilentExecDiscard 吞错形状在本族那份文件里必须为零。
func TestFence_ArchiveDaoHasNoSilentExecDiscard(t *testing.T) {
	code := stripLineComments(readArchiveDao(t))
	// 空集闸门：扫描得落在真代码上，否则「零违规」是压根没读到调用点读出来的。
	if n := strings.Count(code, "d.ds.Exec"); n < 4 {
		t.Fatalf("conversation_dao_archive.go 里只认出 %d 处 d.ds.Exec 调用，定位方式可能已失效", n)
	}
	if m := silentTaskExec.FindAllString(code, -1); len(m) > 0 {
		t.Fatalf("副仓那份 DAO 里有 %d 处把 Exec 错误丢给下划线的裸调（读失败与「副仓为空」不可分）：%s",
			len(m), strings.Join(m, "\n"))
	}
}

// TestArchiveStatDistinguishesFailureFromEmpty 钉「失败」与「空档」在返回值上必须可分。
//
// 这一条不是形式主义：接口只回三个 int 时，唯一的失败形状就是把它们全留成 0，
// 而调用方那句短路判据 `cur == e.maxSeq && cnt == len(e.docs)` 在**缓存本来为空**时
// 会把「库里读不出来」当成「一个字没动」直接返回——于是这一轮连一次取数都不会发生，
// [召回记忆] 整块缺席，且没有一行日志。回错误之后调用方才有资格说「这一轮我什么都不知道」。
//
// 两个方向都得量，少一个就是假判据：
//   - 只量「失败要回错误」：把失败也写成回错误、但顺手把空档也当错误报，照样过——
//     那样调用方会永远不动缓存，副仓再也进不了索引（另一种静默失效，方向相反）；
//   - 只量「空档回 (0,0,0,nil)」：吞错那个原形状本来就长这样，量不出修复。
//
// 故障是真造出来的（关掉连接池），不是拿假 DAO 骗自己——那正是本文件上面那条形状判据
// 解释过「为什么只能静态判」的那件事的另一半：读数失败能造，写入失败也能造。
func TestArchiveStatDistinguishesFailureFromEmpty(t *testing.T) {
	ds, _ := newArchiveTestStore(t)
	d := NewConversationDao(ds)

	// 先量「空档」这一头：会话父行在、副仓一条都没有 ⇒ 三个 0 且没有错误。
	mn, mx, cnt, err := d.ArchiveStat("s-a")
	if err != nil || mn != 0 || mx != 0 || cnt != 0 {
		t.Fatalf("空副仓该是 (0,0,0,nil)，实际 (%d,%d,%d,%v)：把「没有归档」报成故障，调用方就永远不敢动缓存", mn, mx, cnt, err)
	}

	d.AppendArchive(archiveRowFor("s-a", "第一条原文"))
	if _, _, c, e := d.ArchiveStat("s-a"); e != nil || c != 1 {
		t.Fatalf("落一条后应读到 1 行且无错误，实际 (%d,%v)", c, e)
	}

	// 再量「故障」这一头：关掉连接池之后，同一条读数必须回错误，且三个数不许是半截读数。
	if e := ds.Close(); e != nil {
		t.Fatalf("关掉测试库失败：%v", e)
	}
	mn, mx, cnt, err = d.ArchiveStat("s-a")
	if err == nil {
		t.Fatalf("库都关了，ArchiveStat 却回 (nil) —— 错误又被吞回去了：(%d,%d,%d)", mn, mx, cnt)
	}
	if mn != 0 || mx != 0 || cnt != 0 {
		t.Fatalf("失败时三个数必须全 0（半截读数递进判据比回零更糟），实际 (%d,%d,%d)", mn, mx, cnt)
	}
}
