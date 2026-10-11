package impl

// 第 6 轮 P0-7：删除会话时副仓（context_archives）没人清，而默认会话 id 是确定性的
// （common.DefaultSession = "default-"+workerID），WorkerSessionDao.Ensure 还会把软删的行复活
// —— 于是「删掉的会话」的原始工具输出会被下一轮同一个会话 id 召回进模型上下文。
//
// 本文件钉的是**修法成立的另一半**：清掉库里那几行之后，进程内的会话缓存必须自己跟上。
// 如果它跟不上，光删库是假修——服务不重启，缓存里那些已经消失的原文会一直喂给模型，
// 而没有任何一条日志会说「这里还留着已删会话的内容」。
//
// 判据落在 loadArchive 的那条短路上：`cur == e.maxSeq && cnt == len(e.docs)`。
// 整清之后三个读数全变 0，短路必然失效；而 (minCur=0) 让 archiveHeadCount 一律算 0，
// 于是 `need = cnt - keep` 为负 ⇒ 走整档重建 ⇒ resetArchive 把 docs/indexed/entities 全清。
// 这条链每一环都是可改的，所以逐环钉一遍，而不是只钉最后一句「召回块没了」。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// blocksOf 把 buildMemoryMessages 的产物拼成一段可比对的文本。
func blocksOf(ms []model.ChatMessage) string {
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func recallIndexOf(ms []model.ChatMessage) string {
	for _, m := range ms {
		if strings.HasPrefix(m.Content, "[召回记忆") {
			return m.Content
		}
	}
	return ""
}

// TestDroppedArchivesSelfHealWarmCache 库里的行没了 ⇒ 缓存必须在**下一轮**自己清空，
// 且那一轮不得再端出召回块。
func TestDroppedArchivesSelfHealWarmCache(t *testing.T) {
	a, probe := newArchiveProbeAgent(t, "r6-drop")
	sid := probe.sid
	e := a.rt().get(sid)

	a.conversationDao.AppendArchive(archRow(sid, "第一次输出：连接 127.0.0.1:6379 失败", "port 6379"))
	a.conversationDao.AppendArchive(archRow(sid, "第二次输出：改端口为 6380 后重试", "port 6380"))

	ms := a.buildMemoryMessages(sid, []model.ChatMessage{
		{Role: model.RoleUser, Content: "刚才那个报错的端口是多少"},
	}, a.config, nil)
	if len(e.docs) != 2 {
		t.Fatalf("前置条件没搭起来：缓存应有 2 条，实际 %d", len(e.docs))
	}
	if !strings.Contains(blocksOf(ms), "[召回记忆") {
		t.Fatalf("前置条件没搭起来：这一轮本该有召回块")
	}

	// 整清该会话副仓（这就是删除会话时新增的那一刀）。
	n, err := a.conversationDao.DropArchiveSession(sid)
	if err != nil {
		t.Fatalf("清副仓失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("应清掉 2 行，实际 %d", n)
	}

	// 下一轮：短路必须失效、走整档重建、缓存归空、召回块不再出现。
	ms2 := a.buildMemoryMessages(sid, []model.ChatMessage{
		{Role: model.RoleUser, Content: "刚才那个报错的端口是多少"},
	}, a.config, nil)
	if len(e.docs) != 0 || len(e.indexed) != 0 {
		t.Fatalf("库已清空而缓存还留着 %d 条原文（docs=%d indexed=%d）——已删会话的内容仍在喂模型",
			len(e.docs), len(e.docs), len(e.indexed))
	}
	if e.maxSeq != 0 || e.totalRun != 0 {
		t.Fatalf("体量读数没跟着归零：maxSeq=%d totalRun=%d", e.maxSeq, e.totalRun)
	}
	if len(e.entities) != 0 {
		t.Fatalf("锚点实体没清：还留着 %v（它们也来自已删会话）", e.entities)
	}
	if got := recallIndexOf(ms2); got != "" {
		t.Fatalf("清空后那一轮仍端出召回块：\n%s", got)
	}
	// 重建路径的窗口必须是 0（整档），而不是沿用旧的 since=maxSeq——
	// 那证明走的确实是「短路失效 → 重建」这条支路，而不是恰好读空。
	last := probe.windows[len(probe.windows)-1]
	if last != 0 {
		t.Fatalf("清空后应整档重建（窗口 0），实际窗口=%d", last)
	}
}

// TestArchiveReadFailuresAreLoud 副仓每一支出错口必须「带族前缀 + 带会话 id」地出声。
//
// 为什么用静态判据而不是行为判据：探针能注入 err、也能断言「maxSeq 没推进」，
// 但没有任何判据能从外部观察「这一轮有没有一行日志说明是库读不出来」。
// 而那恰是本轮要修的形状——召回静默停在旧状态时，账面与「副仓本来就是空的」一模一样。
// （同一族：阶段 5 的 AppendUser 吞错回 id；那时也是「日志有、读数说谎」。）
//
// 判据写成一对：正向逐条点名，反向禁止「`if err != nil { return }`」这种裸 return。
// 只写正向的话，把 Warn 挪到函数末尾那种改法也能过；只写反向的话，一处都删了反而像「更干净」。
//
// 第 7 轮把这里的「Warn 恰好 2 处」换成了**按名字逐条点名**：计数钉的是形状而不是主张，
// 给 loadArchive 补上第三支出错误的口（状态读数取不到）会让它因正确理由变红——
// 那种红只会诱导「把 2 改成 3」，而改成 3 之后这条判据依然只是在一个数字上打转。
// 覆盖面（每一支 err 分支都出声、不许漏一支）现在由 archive_failure_parity_fence_test.go
// 按整类判，那条才是会随族长大的那一格；这里退成「已点名的三支一支不许少」。
func TestArchiveReadFailuresAreLoud(t *testing.T) {
	src := readImplSource(t, "recall.go")
	fn := implFuncBody(t, src, "func (a *DefaultAgent) loadArchive(sessionID string, e *sessionRecall) {")

	// 下限闸：清单被删空时下面的循环会空转 = 假绿。
	messages := []string{"副仓状态读数取不到", "副仓增量读取失败", "副仓整档重建读取失败"}
	// 清单短了算不算漏检由上面那条「每支 err 分支都出声」的整类判据兜着，这里不再数自己的字面量。
	if bare := regexp.MustCompile(`err != nil \{\s*return`).MatchString(fn); bare {
		t.Fatalf("出现了「if err != nil 直接 return、没出声」的错误分支：\n%s", fn)
	}
	// 每一条都必须是「族前缀 + 会话 id」的形状：只有「读失败」三个字的话，多会话进程里定不出是哪一路。
	for _, m := range messages {
		if !strings.Contains(fn, `log.Warn("[anti-amnesia] `+m) {
			t.Fatalf("少了 %q 那一支的出声（或它不是带族前缀的 Warn）", m)
		}
		at := strings.Index(fn, m)
		tail := fn[at:]
		end := strings.Index(tail, "\n")
		if end < 0 {
			end = len(tail)
		}
		if !strings.Contains(tail[:end], "session=\" + sessionID +") {
			t.Fatalf("%q 那条日志没带会话 id：%s", m, strings.TrimSpace(tail[:end]))
		}
	}
}
