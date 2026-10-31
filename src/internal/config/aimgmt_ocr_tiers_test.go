package config

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestOcrEngineOffersEveryTier 钉「面板上有的档位」与「存得进去的档位」是同一张清单。
//
// 为什么单开一条：enum 落盘那一段是按 opts 名单逐条比对的，名单外的值整条静默丢弃
// （见 TestOcrEngineRejectsUnknownValue）。所以「fields 里漏登记 windows」这种改法
// 不会有任何编译错、也不会有任何错误日志——面板下拉里点它一下，落库还是 local，
// 用户以为换成了系统自带 OCR，实际仍在跑本地模型。只有现读 options 再回环一次才拦得住。
//
// 名字里不写条数：这张清单已经长过两次（windows、v6），写死数字的下一步就是它变成假话。
// 工厂侧认不认这些档，由 engine 包的 TestOcrEngineTierListRoutesSomewhere 现读这张表去问。
func TestOcrEngineOffersEveryTier(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	row := schemaRow(t, c.AllConfig(), "ocrEngine")
	got := strings.Join(row.StrList("options"), ",")
	// 次序也是承诺的一部分：下拉框就按这个次序排，缺序会把「系统自带」挤到看不见的位置。
	// local 排第一是「出厂走本地」那条承诺在面板上的形状。
	if want := "local,v6,windows,model,off"; got != want {
		t.Fatalf("OCR 引擎档位清单是 %q，应为 %q", got, want)
	}

	// 回环逐档现读那份清单，别再抄一遍：抄第二遍的那一处会先烂掉（上面那条已经钉了内容）。
	for _, tier := range row.StrList("options") {
		patch := jsonx.NewObject()
		patch.Put("ocrEngine", tier)
		c.UpdateConfig(patch)
		if back := c.OcrEngineKind(); back != tier {
			t.Fatalf("档位 %s 写进去读回来是 %q —— opts 名单与运行期取值域已经不同源", tier, back)
		}
	}
}
