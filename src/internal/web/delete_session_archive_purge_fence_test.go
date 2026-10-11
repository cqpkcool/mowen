package web

// 删除会话必须连带清掉该会话的无损副仓（context_archives）——第 6 轮 P0-7 的围栏。
//
// 形状：软删会话那一路（SessionHandler.deleteSession）删了 tasks 行、停了在途任务、清了默认会话指针，
// 唯独没动副仓。而副仓唯一的清理口是 `ClearSession`，它只被「清空会话」和「删除员工」两条路调用。
// 后果不是磁盘占多几行那么温和：默认会话 id 是**确定性**的（common.DefaultSession = "default-"+workerID），
// 且 WorkerSessionDao.Ensure 明写要「把曾被软删的默认会话复活，否则 worker 会永久失去默认会话」，
// 于是删完之后用户再发一句，同一个会话 id 被端回来，`loadArchive` 按 session_id 原样把**已删会话的
// 工具输出全文**并进召回缓存，[召回记忆] 里就是那个用户已经删掉的会话的内容。
// 用户视角：「我删了那个会话，模型还在引用它里面的东西」。全程没有任何一条日志。
//
// 为什么不钉「session_handler.go 里有没有 DropArchiveSession」这一句：那是黑名单式 Contains，
// 换一种清理写法（挪进 DAO 触发器、或改叫别的名字）就躲过，而下一第三条删除入口照样漏。
// 钉的是**整类不变量**：凡是调 `sessions.Delete(` 的函数体，同一个函数体内必须有副仓清理动作
// （`DropArchiveSession(` / `memory.Clear(` / `ClearSession(` 三选一，都是现行可达的清理口）。
// 员工删除那条路（worker_crud_handler.remove）已经在用 memory.Clear，它天然满足，不需要为它开例外。

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// archivePurgeMarks 认得出「把这个会话的副仓清掉」的几种写法。
// 三个都收：本围栏要钉的是「有没有动手」，不是「动的是哪一支方法」。
var archivePurgeMarks = []string{"DropArchiveSession(", "memory.Clear(", "ClearSession("}

// sessionDeleteSite 一处会话软删调用及其所在函数体里有没有副仓清理动作。
type sessionDeleteSite struct {
	file, fn   string
	purgeAt    int // 最早的清理动作偏移；没有则 -1
	deleteMark string
}

// scanSessionDeleteBody 在**一段**已去注释的源码里找出 `sessions.Delete(` 调用并判定它所属函数体。
// 单独抽出来是为了能让对照用例喂它一段假源码——检测器自己也可能以同一种方式失灵。
func scanSessionDeleteBody(src, file string) []sessionDeleteSite {
	var out []sessionDeleteSite
	hits := regexp.MustCompile(`\.sessions\.Delete\(`).FindAllStringIndex(src, -1)
	if len(hits) == 0 {
		return nil
	}
	cuts := []int{0}
	for _, idx := range regexp.MustCompile(`(?m)^func `).FindAllStringIndex(src, -1) {
		cuts = append(cuts, idx[0])
	}
	for _, h := range hits {
		start := 0
		name := "?"
		for _, c := range cuts {
			if c <= h[0] {
				start = c
			}
		}
		if m := regexp.MustCompile(`^func (\([^)]*\) )?([A-Za-z0-9_]+)`).FindStringSubmatch(src[start:]); m != nil {
			name = m[2]
		}
		body := src[start:]
		purge := -1
		mark := ""
		for _, p := range archivePurgeMarks {
			if i := strings.Index(body, p); i >= 0 && (purge < 0 || i < purge) {
				purge, mark = i, p
			}
		}
		out = append(out, sessionDeleteSite{file, name, purge, mark})
	}
	return out
}

// sessionDeleteSites 扫全仓非测试源码里的会话软删调用点。
func sessionDeleteSites(t *testing.T) []sessionDeleteSite {
	t.Helper()
	var sites []sessionDeleteSite
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sites = append(sites, scanSessionDeleteBody(goStripLineComments(lf(string(b))), p)...)
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 ../ 失败：%v", err)
	}
	return sites
}

// TestEverySessionDeleteAlsoDropsTheArchive 整类不变量：删会话 ⇒ 副仓跟着走。
func TestEverySessionDeleteAlsoDropsTheArchive(t *testing.T) {
	sites := sessionDeleteSites(t)
	// 下限闸：认不出删除点＝围栏空转，「零条违规」从此无从判真假。
	if len(sites) < 2 {
		t.Fatalf("只认出 %d 处会话软删（下限 2）：写法漂移或调用被改名，本围栏已空转：%v", len(sites), sites)
	}
	for _, s := range sites {
		if s.purgeAt < 0 {
			t.Fatalf("%s 的 %s 软删了会话却没有清副仓：默认会话 id 是确定性的、且 Ensure 会复活软删行，"+
				"下一次聊天就能召回这个「已删除会话」的工具输出原文（[召回记忆] 里出现用户已删的内容），"+
				"而且副仓行永不再回收", s.file, s.fn)
		}
	}
}

// TestArchivePurgeIsNotDeferred 清理动作不许挂成 defer：文本顺序判据对 defer 失明
// （defer 语句仍写在函数体内），但语义上它到返回才跑——那时会话行早已软删、响应已发出，
// 中途 panic 的话这一刀根本不会落下，而这正是「删除失败但副仓已清」最难归因的一形。
func TestArchivePurgeIsNotDeferred(t *testing.T) {
	h := readGo(t, "handler/session_handler.go")
	fn := goFuncBody(t, h, "func (h *SessionHandler) deleteSession(c *services.Ctx) error {")
	// 只禁「defer 那一支带着清理」这一形；与日志、锁之类的 defer 无关。
	for _, line := range strings.Split(fn, "\n") {
		if strings.Contains(line, "defer") && strings.Contains(line, "DropArchiveSession(") {
			t.Fatalf("副仓清理被挂成 defer：%s", strings.TrimSpace(line))
		}
	}
	// 清理必须排在软删之后、响应之前：排在 Delete 之前等于「删除失败了却已经把数据清了」。
	del := strings.Index(fn, "h.owner.sessions.Delete(")
	pur := strings.Index(fn, "DropArchiveSession(")
	if del < 0 || pur < 0 {
		t.Fatalf("deleteSession 里认不出「软删 + 清副仓」这一对（Delete=%d Purge=%d）：\n%s", del, pur, fn)
	}
	if pur < del {
		t.Fatalf("副仓清理排在会话软删之前：删除失败时数据已经没了")
	}
	if ok := strings.Contains(fn, "c.OkEmpty()"); !ok {
		t.Fatal("deleteSession 的响应出口变了，本围栏的顺序判据（清理在响应之前）失去抓手")
	}
	if ok := strings.Index(fn, "c.OkEmpty()") < pur; ok {
		t.Fatalf("副仓清理排在响应写出之后：客户端已收到 200，服务端还没动手")
	}
}

// TestArchivePurgeErrorIsNotSwallowed 清失败必须出声。
//
// 这一格看着像形式主义（都已经调了，还不许吞错误？），但它守的正是本轮要根治的那族形状：
// `AppendUser` 上一轮就是因为把 DAO 错误吞进一行 Warn、又回了一个「看着像成功」的 id，
// 让上游两个读数集体说谎。这里同理——`DropArchiveSession` 是有返回值的，
// 把它调成 `_ =` 或直接裸调，删除失败就只剩「用户以为删了」这一个后果，事后无从归因。
func TestArchivePurgeErrorIsNotSwallowed(t *testing.T) {
	h := readGo(t, "handler/session_handler.go")
	fn := goFuncBody(t, h, "func (h *SessionHandler) deleteSession(c *services.Ctx) error {")
	if !regexp.MustCompile(`if _, err := h\.owner\.conversations\.DropArchiveSession\(sid\); err != nil \{`).MatchString(fn) {
		t.Fatalf("副仓清理的返回值没被收下判错（形状变了，本围栏失去抓手）：\n%s", fn)
	}
	if !strings.Contains(fn, `log.Error("删除会话时清副仓失败`) {
		t.Fatalf("副仓清理失败没有出声：删除会话只剩「用户以为删了」这一个可观察后果，事后无从归因：\n%s", fn)
	}
	// 不许把它升级成 panic/500：会话行此刻已经软删成功了，报「删除失败」是另一种说谎。
	if strings.Contains(fn, "panic(err)") && strings.Index(fn, "panic(err)") > strings.Index(fn, "DropArchiveSession(") {
		t.Fatalf("副仓清理失败被上抛成 500：会话已经删掉了，这个响应内容是假的")
	}
}

// TestArchivePurgeFenceCatchesASyntheticViolation 对照：检测器必须真的杀得掉。
// 少了这一格，上面两条的「零违规」有可能只是扫描器瞎了。
func TestArchivePurgeFenceCatchesASyntheticViolation(t *testing.T) {
	naive := "package handler\n\nfunc (h *SessionHandler) deleteSession(c *services.Ctx) error {\n" +
		"\th.owner.sessions.Delete(sid)\n\tc.OkEmpty()\n\treturn nil\n}\n"
	got := scanSessionDeleteBody(naive, "synthetic.go")
	if len(got) != 1 {
		t.Fatalf("对照用例没认出那一处软删：%v", got)
	}
	if got[0].purgeAt >= 0 {
		t.Fatalf("对照用例本该判违规，却认出了清理动作（mark=%s）：检测器失灵", got[0].deleteMark)
	}

	fixed := strings.Replace(naive, "\th.owner.sessions.Delete(sid)",
		"\th.owner.sessions.Delete(sid)\n\th.owner.conversations.DropArchiveSession(sid)", 1)
	got2 := scanSessionDeleteBody(fixed, "synthetic.go")
	if len(got2) != 1 || got2[0].purgeAt < 0 {
		t.Fatalf("补上清理之后仍判违规：%v", got2)
	}

	// 第三形：清理写在**另一个函数**里——按调用点逐个判才不会被同文件的别处替它过关。
	elsewhere := "package handler\n\nfunc (h *SessionHandler) helper() {\n" +
		"\th.owner.memory.Clear(sid)\n}\n\nfunc (h *SessionHandler) deleteSession(c *services.Ctx) error {\n" +
		"\th.owner.sessions.Delete(sid)\n\treturn nil\n}\n"
	if g3 := scanSessionDeleteBody(elsewhere, "synthetic.go"); len(g3) != 1 || g3[0].purgeAt >= 0 {
		t.Fatalf("别的函数里的清理替 deleteSession 过关了（按调用点判这条没生效）：%v", g3)
	}
}
