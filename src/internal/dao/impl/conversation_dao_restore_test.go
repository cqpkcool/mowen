package impl

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护 messages.in_context 的**逆方向**写口（放回上下文）与那一列的第一个读口。
//
// 有了 FoldOutOfContext 之后，「哪些行不进了」变成用户可以改的东西；能改就得能读回来、
// 能改回去，否则手动压缩是一次单向门。于是这里要钉的三件事与折叠那本对称，但方向相反：
//  1. 放回只能改到**当前不在上下文里**的那几条 —— 把已经在上下文里的行数成「恢复」，
//     回包就在报一次没发生的操作；
//  2. 仍然只改 in_context 这一列，行仍然一条不删；
//  3. 两个方向必须是两个方法。合成一个带方向参数的写口，就是把「传反一次」变成可能，
//     而传反的后果是一次静默的批量失忆或一次静默的批量塞回。

// TestConversationDao_RestoreSQLShape 钉那条 UPDATE 的语义，与 FoldSQLShape 同一手法。
//
// 为什么两个方向都要一份静态围栏：行为用例能抓住「改错行」，抓不住「有人把 in_context=0
// 那个幂等条件删掉」——删掉之后重复恢复那格照样绿（第二次 RowsAffected 还是 0，因为
// in_context 已经是 1，SQLite 不报 changed），只有 SQL 文本这一格能看见那个条件没了。
func TestConversationDao_RestoreSQLShape(t *testing.T) {
	src, err := os.ReadFile("conversation_dao_message.go")
	if err != nil {
		t.Fatalf("读取 conversation_dao_message.go 失败: %v", err)
	}
	raw := string(src)
	const sig = "func (d *ConversationDao) RestoreIntoContext("
	at := strings.Index(raw, sig)
	if at < 0 {
		t.Fatal("conversation_dao_message.go 里找不到 RestoreIntoContext：放回这一路没有写口了")
	}
	body := raw[at:]
	nl := strings.Index(body, "\n")
	if end := strings.Index(body[nl:], "\n}"); end > 0 {
		body = body[:nl+end]
	}
	for _, want := range []string{"SET in_context=1", "session_id=?", "outOfContextPred", "id IN ("} {
		if !strings.Contains(body, want) {
			t.Fatalf("RestoreIntoContext 的 SQL 缺 %q：放回必须只改 in_context、只按会话圈定、只点名行、且用那道「本来会进上下文现在不进了」的判据", want)
		}
	}
	for _, seg := range regexp.MustCompile(`SET\s+(\S+)`).FindAllStringSubmatch(body, -1) {
		if seg[1] != "in_context=1" {
			t.Fatalf("RestoreIntoContext 的 UPDATE 赋值给了 %q：放回不许改 in_context 以外的列", seg[1])
		}
	}
	if strings.Contains(body, "DELETE") {
		t.Fatal("RestoreIntoContext 里出现 DELETE：这一族的前提是行从来没被删过")
	}
}

// TestConversationDao_TwoDirectionsAreTwoMethods 两个方向不许合成为一个带方向参数的写口。
//
// 折叠那一条的 SQL 被钉死只许赋值 in_context=0（FoldSQLShape），这一条只许赋值 =1。
// 真有人把它们并成一个方法，那两条围栏会同时失去锚点签名而一起红 —— 但红的是「找不到函数」，
// 看不出是合并引起的，所以这一格明确点名「两个签名都得在，且各自体内没有对方的赋值」。
func TestConversationDao_TwoDirectionsAreTwoMethods(t *testing.T) {
	src, err := os.ReadFile("conversation_dao_message.go")
	if err != nil {
		t.Fatalf("读取 conversation_dao_message.go 失败: %v", err)
	}
	raw := string(src)
	for _, c := range []struct{ sig, own, other string }{
		{"func (d *ConversationDao) FoldOutOfContext(", "SET in_context=0", "SET in_context=1"},
		{"func (d *ConversationDao) RestoreIntoContext(", "SET in_context=1", "SET in_context=0"},
	} {
		at := strings.Index(raw, c.sig)
		if at < 0 {
			t.Fatalf("找不到 %q：软移出与放回必须是两个方法", c.sig)
		}
		body := raw[at:]
		nl := strings.Index(body, "\n")
		if end := strings.Index(body[nl:], "\n}"); end > 0 {
			body = body[:nl+end]
		}
		if !strings.Contains(body, c.own) {
			t.Fatalf("%s 体内没有 %q", c.sig, c.own)
		}
		if strings.Contains(body, c.other) {
			t.Fatalf("%s 体内出现了 %q：两个方向被混进了同一个写口", c.sig, c.other)
		}
	}
}

// listOutOf 读那份清单并拦下 error。ListOutOfContext 与 CountOutOfContext 的返回形状不同
// （前者带 error，后者只给数），夹具里每处都摊开写会淹掉断言，所以收在这一个测试助手里 ——
// 不为它给生产 DAO 加一个 Must 变体。
func listOutOf(t *testing.T, conv *ConversationDao, sid string) []*services.MessageRow {
	t.Helper()
	list, err := conv.ListOutOfContext(sid)
	if err != nil {
		t.Fatalf("ListOutOfContext(%s) 失败: %v", sid, err)
	}
	return list
}

// foldSome 播 n 条、折掉前 k 条，返回全部 id。
func foldSome(t *testing.T, ds *DataStore, conv *ConversationDao, sid string, n, k int) []string {
	t.Helper()
	ids := seedFoldSession(t, ds, conv, sid, n)
	got, err := conv.FoldOutOfContext(sid, ids[:k])
	if err != nil || got != k {
		t.Fatalf("播种折叠失败：n=%d got=%d err=%v", k, got, err)
	}
	return ids
}

// TestConversationDao_RestoreOnlyTouchesFoldedRows 点名全部五条，只有真被折掉的那两条算改到。
//
// 那三条本来就在上下文里的行必须**不计入** restored —— 上层拿 restored 当「这次放回了几条」
// 报给人看，也拿它决定要不要重算读数（0 条就不该归零 sent_tokens）。
func TestConversationDao_RestoreOnlyTouchesFoldedRows(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := foldSome(t, ds, conv, "s-test", 5, 2)

	n, err := conv.RestoreIntoContext("s-test", ids)
	if err != nil {
		t.Fatalf("RestoreIntoContext 失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("只该改到那 2 条已移出的，got %d", n)
	}
	if got := conv.CountContext("s-test"); got != 5 {
		t.Fatalf("放回后上下文应是 5 条，got %d", got)
	}
	if left := listOutOf(t, conv, "s-test"); len(left) != 0 {
		t.Fatalf("已移出的清单该空了，还剩 %d 条", len(left))
	}
}

// TestConversationDao_RestoreIsScopedToSession 拿别的会话的 id 放回，一条都不许动。
func TestConversationDao_RestoreIsScopedToSession(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	mine := foldSome(t, ds, conv, "s-test", 3, 2)
	theirs := foldSome(t, ds, conv, "s-other", 3, 2)

	if n, err := conv.RestoreIntoContext("s-test", theirs); err != nil || n != 0 {
		t.Fatalf("跨会话的 id 清单不该放回任何行，got n=%d err=%v", n, err)
	}
	if got := conv.CountContext("s-other"); got != 1 {
		t.Fatalf("别人的上下文不该被放回过，got 剩 %d 条", got)
	}
	// 反向：拿 s-test 的 id 去放回 s-other，同样 0 条。
	if n2, _ := conv.RestoreIntoContext("s-other", mine); n2 != 0 {
		t.Fatalf("拿 s-test 的 id 去放回 s-other 应改 0 条，got %d", n2)
	}
	if got := conv.CountContext("s-test"); got != 1 {
		t.Fatalf("s-test 应仍剩 1 条在上下文里，got %d", got)
	}
}

// TestConversationDao_RestoreIsIdempotentAndKeepsContent 重复放回第二次改到 0 条，且 content 一字未动。
func TestConversationDao_RestoreIsIdempotentAndKeepsContent(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := foldSome(t, ds, conv, "s-test", 4, 3)
	if _, err := conv.RestoreIntoContext("s-test", ids[:3]); err != nil {
		t.Fatalf("第一次放回失败: %v", err)
	}
	n, err := conv.RestoreIntoContext("s-test", ids[:3])
	if err != nil {
		t.Fatalf("第二次放回失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("重复放回同一批应改到 0 条，got %d", n)
	}
	all, _ := conv.ListHistory("s-test", 0, 0)
	for _, r := range all {
		if want := "第" + strings.TrimPrefix(r.ID, "s-test-m") + "条"; r.Content != want {
			t.Fatalf("放回不许改 content：%s 的正文成了 %q（应为 %q）", r.ID, r.Content, want)
		}
	}
}

// TestConversationDao_RestoreEmptyInputsAreNoops 空清单是 0 条，**不**解释成「全部」。
//
// 这一格看着像等价变异体杀不掉的守卫，其实不是：如果实现把空清单当成「整会话放回」，
// 上面那条「只改点名行」的用例会红，而这条会红得没有指向性。两条都要。
func TestConversationDao_RestoreEmptyInputsAreNoops(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	foldSome(t, ds, conv, "s-test", 3, 2)
	for _, c := range []struct {
		sid string
		in  []string
	}{{"", nil}, {"s-test", nil}, {"s-test", []string{}}} {
		n, err := conv.RestoreIntoContext(c.sid, c.in)
		if err != nil {
			t.Fatalf("sid=%q ids=%v 不该报错: %v", c.sid, c.in, err)
		}
		if n != 0 {
			t.Fatalf("sid=%q ids=%v 应放回 0 条（空清单不是「全部」），got %d", c.sid, c.in, n)
		}
	}
	if got := conv.CountContext("s-test"); got != 1 {
		t.Fatalf("空输入不该动任何行，got 剩 %d 条", got)
	}
}

// TestConversationDao_RestoreChunksUnderParamLimit 分片上限与折叠同源（foldChunk）。
func TestConversationDao_RestoreChunksUnderParamLimit(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := foldSome(t, ds, conv, "s-test", foldChunk+7, foldChunk+7)
	if got := conv.CountContext("s-test"); got != 0 {
		t.Fatalf("播种后上下文应是 0 条，got %d", got)
	}
	n, err := conv.RestoreIntoContext("s-test", ids)
	if err != nil {
		t.Fatalf("跨分片放回失败: %v", err)
	}
	if n != foldChunk+7 {
		t.Fatalf("应放回 %d 条，got %d", foldChunk+7, n)
	}
}

// TestConversationDao_ListOutOfContextIsExactlyTheFoldedRows 读口与写口必须量同一批行。
//
// 三条各管一头：条数与 CountOutOfContext 一致（弹窗那行的计数与弹窗里的清单不能是两个答案）、
// 顺序按 seq 升序（列表按对话原序排，否则人找不到那条在哪）、原文**在**（这一支存在的全部
// 理由就是读回未截断的原文，它要是学 ListCompactions 省列，弹窗就成了一片空白）。
func TestConversationDao_ListOutOfContextIsExactlyTheFoldedRows(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := foldSome(t, ds, conv, "s-test", 6, 3)

	list := listOutOf(t, conv, "s-test")
	if len(list) != 3 {
		t.Fatalf("已移出的应是 3 条，got %d", len(list))
	}
	if n := conv.CountOutOfContext("s-test"); n != len(list) {
		t.Fatalf("CountOutOfContext=%d 与清单条数 %d 不一致", n, len(list))
	}
	for i, r := range list {
		if r.ID != ids[i] {
			t.Fatalf("第 %d 条应是 %s（seq 升序），got %s", i, ids[i], r.ID)
		}
		if want := "第" + strings.TrimPrefix(r.ID, "s-test-m") + "条"; r.Content != want {
			t.Fatalf("%s 的原文成了 %q（应为 %q）：这一支就是来读原文的", r.ID, r.Content, want)
		}
		if r.InContext {
			t.Fatalf("%s 读回来还标着 in_context=1，那它就不该出现在这份清单里", r.ID)
		}
	}
	// 上下文里那三条一条都不该在这份清单里。
	if got := conv.CountContext("s-test"); got != 3 {
		t.Fatalf("仍在上下文里的应是 3 条，got %d", got)
	}
}

// daoFuncBody 从源码里切出一个函数体（到下一个顶层 `}` 为止），供本文件的文本围栏复用。
func daoFuncBody(raw, sig string) string {
	at := strings.Index(raw, sig)
	if at < 0 {
		return ""
	}
	body := raw[at:]
	nl := strings.Index(body, "\n")
	if end := strings.Index(body[nl:], "\n}"); end > 0 {
		body = body[:nl+end]
	}
	return body
}

// TestConversationDao_OutOfContextPredIsSharedByThreeReaders 「被移出」这道判据只准有一份。
//
// 三个读者（清单 / 计数 / 放回）各自抄一遍字符串，是这一族最容易长出来的形态：改一个忘了
// 另两个，面板那行说「已移出 5 条」、弹窗里列 0 条、放回又改到 5 条 —— 三处都自洽，
// 拼起来才是假话。所以这里钉的是「三处都引用同一个常量」+「那个常量自己带着两半判据」。
func TestConversationDao_OutOfContextPredIsSharedByThreeReaders(t *testing.T) {
	src, err := os.ReadFile("conversation_dao_message.go")
	if err != nil {
		t.Fatalf("读取 conversation_dao_message.go 失败: %v", err)
	}
	raw := string(src)
	at := strings.Index(raw, "const outOfContextPred = ")
	if at < 0 {
		t.Fatal("conversation_dao_message.go 里没有 outOfContextPred：那道判据又散回各条 SQL 里了")
	}
	decl := raw[at:]
	if nl := strings.Index(decl, "\n"); nl > 0 {
		decl = decl[:nl]
	}
	for _, want := range []string{"in_context=0", "role NOT IN ('notice','error')"} {
		if !strings.Contains(decl, want) {
			t.Fatalf("outOfContextPred 缺 %q：只按列筛会把只给人看的行当成被压走的记录，只按角色筛会漏掉那一列的真实语义", want)
		}
	}
	for _, sig := range []string{
		"func (d *ConversationDao) ListOutOfContext(",
		"func (d *ConversationDao) CountOutOfContext(",
		"func (d *ConversationDao) RestoreIntoContext(",
	} {
		body := daoFuncBody(raw, sig)
		if body == "" {
			t.Fatalf("找不到 %s：这一族的三个读者少了一个", sig)
		}
		if !strings.Contains(body, "outOfContextPred") {
			t.Fatalf("%s 不再引用 outOfContextPred：它和另外两个读者开始量不同的行了", sig)
		}
	}
}

// TestConversationDao_OutOfContextSkipsDisplayOnlyRoles notice / error 两类不进任何一份出口。
//
// 这一格是真实数据里量出来的形状：一次长任务压完，库里 in_context=0 的行**全是**压缩通知，
// 弹窗于是报「共 5 条 · 约 +0 tokens · 5 条查不到归属」。那三条数各自都对得上代码，
// 拼起来却是一句假话，而且「恢复所选」会把系统提示发回模型。
func TestConversationDao_OutOfContextSkipsDisplayOnlyRoles(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := foldSome(t, ds, conv, "s-test", 4, 2)

	noticeIDs := make([]string, 0, 2)
	for i, role := range []string{"notice", "error"} {
		id := "s-test-" + role + "-1"
		conv.AppendMessage(&services.MessageRow{
			ID: id, SessionID: "s-test", Role: role, Content: "只给人看的那一条",
			InContext: false, CreatedAt: int64(900 + i),
		})
		noticeIDs = append(noticeIDs, id)
	}
	// 播种本身要成立：那两行确实落了库，只是不该被这一族看见。
	if all, _ := conv.ListHistory("s-test", 0, 0); len(all) != 6 {
		t.Fatalf("ListHistory 应仍返回全部 6 条（聊天气泡一条不少），got %d", len(all))
	}

	list := listOutOf(t, conv, "s-test")
	if len(list) != 2 {
		t.Fatalf("已移出的应只有被折掉的那 2 条，got %d（多出来的就是只给人看的行）", len(list))
	}
	for i, r := range list {
		if r.ID != ids[i] {
			t.Fatalf("第 %d 条应是真被折掉的 %s，got %s", i, ids[i], r.ID)
		}
		if r.Role == "notice" || r.Role == "error" {
			t.Fatalf("%s（role=%s）被列成「被压缩移走的记录」：它从来没进过上下文", r.ID, r.Role)
		}
	}
	if n := conv.CountOutOfContext("s-test"); n != 2 {
		t.Fatalf("面板那一行的计数应与清单同源：got %d，want 2", n)
	}
	// 点名一条 notice 去放回：改不到就是 0，不能把它塞回模型上下文。
	if n, err := conv.RestoreIntoContext("s-test", noticeIDs); err != nil || n != 0 {
		t.Fatalf("放回 notice/error 应改 0 条，got n=%d err=%v", n, err)
	}
	if got := conv.CountContext("s-test"); got != 2 {
		t.Fatalf("那次点名放回不该动任何行，上下文现有 %d 条（want 2）", got)
	}
}
