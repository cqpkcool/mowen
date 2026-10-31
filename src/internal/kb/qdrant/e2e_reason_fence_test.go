package qdrant

// 跨语言围栏：e2e/verify_qdrant_admin.js 里每一枚「reason 必须含 X」的 needle，
// 必须是产品在这一刻真的拼出来的那一句的子串。
//
// 为什么要有这一格：那本 e2e 的 needle 是人抄的文案，文案住在 Go 里，两边没有任何编译期联系。
// 2026-10-12 就分叉过一次——e2e 还钉着「可能未启动」，而产品早已改口成「端口上没有人在听」
// （rest_test.go 里甚至有一格专门禁止「可能未启动」出现在 reason 中）。症状不是那一格红那么简单：
// run_qdrant_admin.sh 见到失败就把 RC 置非零，后面 ledger / ui-owned / second-start / stopped
// 四段全被 `if [ "$RC" = "0" ]` 级联跳掉，一本 96 条的台账当场只剩 14 条还"看着像过"。
//
// 形状是「拿真 reason 反向对照 e2e 的字面量」，不是「把 e2e 的字面量抄一遍进 Go」：
// 前者在文案改名时立刻红并点名那枚旧 needle，后者只会跟着一起错。
// 下限闸（needle 至少三枚）不是装饰：正则漂了会扫到 0 条，0 条的循环恒绿。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const e2eQdrantAdmin = "../../../../e2e/verify_qdrant_admin.js"

var reasonNeedleRe = regexp.MustCompile(`has\(\s*d\.reason\s*,\s*'([^']+)'`)

// downBlockOf 切出 `if (MODE === 'down') { … }` 那一段。
// 不按整本扫是因为别处还有一格钉的是 503 那句话（「503」压根不在端口没人听的 reason 里），
// 拿它对照这一格的夹具会假红；切段同时把「needle 属于哪条判据」这件事钉死。
func downBlockOf(src string) (string, bool) {
	start := strings.Index(src, "if (MODE === 'down')")
	if start < 0 {
		return "", false
	}
	rest := src[start+len("if (MODE === 'down')"):]
	end := strings.Index(rest, "if (MODE ===")
	if end < 0 {
		return rest, true
	}
	return rest[:end], true
}

func TestE2EReasonNeedlesStillMatchTheProductPhrase(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	r, err := newRest(deadURL, "")
	if err != nil {
		t.Fatalf("newRest：%v", err)
	}
	ok, why := r.probe(context.Background())
	if ok {
		t.Fatal("夹具失效：端口没人听却探到就绪，下面的对照没有意义")
	}

	abs, err := filepath.Abs(e2eQdrantAdmin)
	if err != nil {
		t.Fatalf("绝对路径：%v", err)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("读不到那本 e2e（它被挪走时这一格必须红，不许跳过）：%v", err)
	}
	block, found := downBlockOf(string(b))
	if !found {
		t.Fatalf("%s 里没有 `if (MODE === 'down')` 那一段：整格形状被换了，围栏失明", abs)
	}
	got := reasonNeedleRe.FindAllStringSubmatch(block, -1)
	if len(got) < 3 {
		t.Fatalf("只从 down 段数到 %d 枚 reason needle（期望至少 3）：正则漂了=这格恒绿", len(got))
	}
	for _, m := range got {
		needle := m[1]
		if !strings.Contains(why, needle) {
			t.Errorf("e2e 钉的 needle %q 已不在产品此刻的 reason 里：%s\n⇒ 改文案要同批改那本 e2e，否则整套件级联跳过", needle, why)
		}
	}
}
