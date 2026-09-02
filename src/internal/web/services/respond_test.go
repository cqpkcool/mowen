package services

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// newLoggedServer 起一个真实 http.Server，把 server 的 ErrorLog 接到 buf，
// 用于捕获 net/http 打出的 "superfluous response.WriteHeader call" 告警。
// 只有真实 server 才会产生该告警，httptest.ResponseRecorder 不会。
func newLoggedServer(t *testing.T, r *Router, buf *bytes.Buffer) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(r)
	srv.Config.ErrorLog = log.New(buf, "", 0)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func getBody(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// 核心回归：SSE 打开（已写 200 响应头）之后，handler 再返回 error 或 panic 时，
// 路由层兜底不得再写一次响应头 —— 否则 net/http 会打 superfluous 告警，
// 且失败包络的 JSON 会被混进 SSE 事件流，前端解析错乱。
func TestOpenSse_CommittedGuardsErrorFallback(t *testing.T) {
	cases := []struct {
		name    string
		handler Route
	}{
		{
			name: "SSE后返回error",
			handler: func(c *Ctx) error {
				sse, err := OpenSse(c)
				if err != nil {
					return err
				}
				sse.Send("hello", jsonx.NewObject().Put("k", "v"))
				return errors.New("流建立之后出错")
			},
		},
		{
			name: "SSE后panic业务错误",
			handler: func(c *Ctx) error {
				sse, err := OpenSse(c)
				if err != nil {
					return err
				}
				sse.Send("hello", jsonx.NewObject().Put("k", "v"))
				panic(common.ErrInternal("流建立之后炸了", nil))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := NewRouter()
			r.Get("/sse", tc.handler)
			srv := newLoggedServer(t, r, &buf)

			code, body := getBody(t, srv.URL+"/sse")
			if code != 200 {
				t.Fatalf("SSE 状态码应保持首次写出的 200，实际 %d", code)
			}
			if !strings.Contains(body, "event: hello") {
				t.Fatalf("SSE 事件帧应正常写出，实际: %q", body)
			}
			if strings.Contains(body, `"ok":false`) || strings.Contains(body, "流建立之后") {
				t.Fatalf("失败包络不应混入 SSE 流，实际: %q", body)
			}
			if strings.Contains(buf.String(), "superfluous response.WriteHeader") {
				t.Fatalf("不应出现重复写响应头的告警，实际日志: %s", buf.String())
			}
		})
	}
}

// 非 SSE 场景回归：handler 返回 error 时仍应正常写出失败包络（守卫不能误伤）。
func TestRouter_ErrorStillWritesEnvelopeWhenNotCommitted(t *testing.T) {
	var buf bytes.Buffer
	r := NewRouter()
	r.Get("/boom", func(c *Ctx) error {
		return errors.New("普通接口出错")
	})
	srv := newLoggedServer(t, r, &buf)

	code, body := getBody(t, srv.URL+"/boom")
	if code != 500 {
		t.Fatalf("未提交响应的接口应正常返回 500，实际 %d", code)
	}
	if !strings.Contains(body, "普通接口出错") {
		t.Fatalf("应写出失败包络，实际: %q", body)
	}
	if strings.Contains(buf.String(), "superfluous response.WriteHeader") {
		t.Fatalf("正常错误路径不应有重复写头告警，实际: %s", buf.String())
	}
}

// Ctx 四个写出通道统一受 committed 守卫：已提交后一律忽略，响应体保持首次写出的内容。
func TestCtx_WriteChannelsRespectCommitted(t *testing.T) {
	rec := httptest.NewRecorder()
	c := NewCtx(rec, httptest.NewRequest("GET", "/x", nil), "/x", map[string]string{})

	// 模拟「静态资源 / SSE 已接管连接」
	c.Write(200, "text/plain; charset=utf-8", []byte("RAW"))
	if rec.Body.String() != "RAW" {
		t.Fatalf("首次写出应生效，实际: %q", rec.Body.String())
	}
	firstCode := rec.Code

	// 之后的任何包络写出都必须被忽略
	c.Ok(jsonx.NewObject().Put("a", 1))
	c.OkEmpty()
	c.Fail(500, "INTERNAL", "不该被写出去")
	c.JsonOut(200, jsonx.NewObject().Put("b", 2))
	c.Write(404, "text/plain", []byte("也不该写"))

	if rec.Body.String() != "RAW" {
		t.Fatalf("已提交后不应再追加任何响应体，实际: %q", rec.Body.String())
	}
	if rec.Code != firstCode {
		t.Fatalf("已提交后状态码不应被改写：%d → %d", firstCode, rec.Code)
	}
}
