package web

// 审核队列「读失败」那一支的围栏：页面必须把后端点名的病因画出来，并清掉旧读数。
//
// 为什么用围栏而不是只靠 e2e：后端那条 500 已经带「投递记录读不出来：<原始病因>」，而 `.catch`
// 一旦不接参数（旧写法 `.catch(function () {`）就只画一句「审核队列加载失败」四个字——
// 病因停在回包里没人说，用户看到的那句和「什么都没投过」几乎分不出来。这一支在 Go 侧没有别的
// 出口（不是 handler 的返回值，是嵌进二进制的 JS），所以按盘上原文钉。
//
// e2e 是同一条性质的另一头：`e2e/verify_workflow.js` 第 10c 段注入一份错误信封，量页面上真的
// 出现那句病因、旧读数真的清了。围栏钉形状，e2e 钉真画得出来。

import (
	"strings"
	"testing"
)

// wfReviewsShard 审核队列那一片的分片（改名会先红，不会静默失去覆盖）。
const wfReviewsShard = "static/split/app.js/16g-workflow-reviews.js"

func TestStatic_WorkflowReviewFailureRendersServerCause(t *testing.T) {
	src := readSplitShard(t, wfReviewsShard)

	i := strings.Index(src, "function wfLoadReviews")
	if i < 0 {
		t.Fatalf("%s 里没有 wfLoadReviews 的定义：分片被拆走了？", wfReviewsShard)
	}
	end := strings.Index(src[i:], "\n  }\n")
	if end < 0 {
		t.Fatalf("%s 的 wfLoadReviews 找不到函数结尾，切不出函数体", wfReviewsShard)
	}
	body := src[i : i+end]

	// ① 失败支必须接住错误对象并取它的文案（旧写法 `.catch(function () {` 不收参数）。
	if got := strings.Count(body, ".catch(function (e)"); got != 1 {
		t.Errorf("读失败那一支没接错误对象：.catch(function (e) 出现 %d 次，应为 1（病因会停在回包里没人说）", got)
	}
	if !strings.Contains(body, "e.message") {
		t.Errorf("失败支没把回包里的病因带上页：函数体里没有 e.message")
	}
	// ② 「加载失败」那句必须带病因，不许退化成四个字。
	if strings.Contains(body, "审核队列加载失败</div>") {
		t.Errorf("失败文案又变回光秃秃的「审核队列加载失败」（后面没接病因）")
	}
	// ③ 旧读数要清掉：翻页条归零 + 计数徽标清空，否则上方挂着上一次成功加载的「共 N 条」。
	if got := strings.Count(body, "wfRenderReviewBar(0, 0)"); got != 1 {
		t.Errorf("失败支没把翻页读数清零：wfRenderReviewBar(0, 0) 出现 %d 次，应为 1", got)
	}
	if got := strings.Count(body, "cnt.textContent = ''"); got != 1 {
		t.Errorf("失败支没清计数徽标：cnt.textContent = '' 出现 %d 次，应为 1（旧条数会挂在「待操作」那枚钮上）", got)
	}
	// ④ 两条成功路径的空态文案还在（读失败与真没记录是两件事，谁也不能顶掉谁）。
	for _, s := range []string{"还没有任何投递记录", "暂无待审核的投递"} {
		if !strings.Contains(src, s) {
			t.Errorf("空态文案「%s」没了：读失败与真没记录这两种读数会混成一句", s)
		}
	}
}
