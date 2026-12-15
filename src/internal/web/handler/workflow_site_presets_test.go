package handler

// 批次 9：站点预设清单那一条只读出口（GET /api/ai/workflows/site-presets）。
//
// 钉两件这一族最容易坏的事：
//   - 字面段被 /:id 通配吃掉：注册次序一改，这条就变成「找不到那条工作流」，而下拉只会画成
//     「清单读不出来」，用户根本不知道是路由的事；
//   - 回包与后端那一份清单脱钩： handler 里另抄一份字面量，以后加一家只改了 applypilot，
//     界面上永远少这一家（与「版式清单只问后端」同一条理由）。

import (
	"net/http/httptest"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// spServer 起一条只挂了工作流路由的服务（存储传 nil：这条出口不读库，也不该读库）。
func spServer(t *testing.T) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(nil, nil, nil).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// TestSitePresets_RouteIsLiteralNotWildcard 与 /api/ai/workflows/:id 同段数，必须走字面段。
//
// 差分：存储传 nil 时那条通配会回 503 WORKFLOW_NOT_READY，注册次序错了就会在这里显形——
// 而不是被下拉当成「后端没清单」。
func TestSitePresets_RouteIsLiteralNotWildcard(t *testing.T) {
	out := candRawCall(t, spServer(t), "GET", "/api/ai/workflows/site-presets", "", nil, 200)
	if code, _ := out["code"].(string); code == "WORKFLOW_NOT_READY" {
		t.Fatal("site-presets 被 /api/ai/workflows/:id 通配吃掉了：字面段必须排在通配之前注册")
	}
}

// TestSitePresets_BodyIsTheBackendListVerbatim 回包的每一行就是 applypilot.SitePresets 的那几行。
func TestSitePresets_BodyIsTheBackendListVerbatim(t *testing.T) {
	d := wfData(t, candRawCall(t, spServer(t), "GET", "/api/ai/workflows/site-presets", "", nil, 200))
	rows, _ := d["sites"].([]any)
	if len(rows) != len(applypilot.SitePresets) {
		t.Fatalf("行数与后端那份清单对不上：回包 %d 行，清单 %d 行（说明这里另抄了一份）",
			len(rows), len(applypilot.SitePresets))
	}
	for i, p := range applypilot.SitePresets {
		m, _ := rows[i].(map[string]any)
		if m == nil {
			t.Fatalf("第 %d 行不是对象：%v", i+1, rows[i])
		}
		if m["name"] != p.Name || m["domain"] != p.Domain || m["homeUrl"] != p.HomeURL {
			t.Errorf("第 %d 行与清单里的第 %d 行不同名同值：%v vs %+v（回包必须是那份清单本身）",
				i+1, i+1, m, p)
		}
	}
}
