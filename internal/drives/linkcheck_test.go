package drives

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsDeadLinkError(t *testing.T) {
	cases := []struct {
		msg  string
		dead bool
	}{
		{"夸克接口返回 HTTP 404：分享已失效", true},
		{"百度分享链接解析失败：可能已失效或需要提取码", true},
		{"阿里云盘未返回 share_token，提取码可能错误或链接已失效", true},
		{"该分享不存在或已过期", true},
		{"Get \"https://t.me/s/abc\": EOF", false},
		{"net/http: TLS handshake timeout", false},
		{"夸克登录态已失效，请重新扫码", false},
		{"proxyconnect tcp: connection refused", false},
	}
	for _, c := range cases {
		got := IsDeadLinkError(&DriveError{Msg: c.msg})
		if got != c.dead {
			t.Errorf("IsDeadLinkError(%q) = %v, want %v", c.msg, got, c.dead)
		}
	}
}

func TestCheckQuarkShareLink(t *testing.T) {
	alive := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/share/sharepage/token" {
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
			return
		}
		if alive {
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"st-ok"}}`))
		} else {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"message":"分享已失效"}`))
		}
	}))
	defer srv.Close()
	old := quarkAPI
	quarkAPI = srv.URL
	defer func() { quarkAPI = old }()

	share := &ShareParseResult{Drive: Quark, ShareCode: "abc123", Passcode: "xy"}
	got := CheckShareLinkCtx(context.Background(), share, nil)
	if !got.Valid || got.Dead {
		t.Fatalf("有效链接被误判: %+v", got)
	}
	alive = false
	got = CheckShareLinkCtx(context.Background(), share, nil)
	if got.Valid || !got.Dead || !strings.Contains(got.Reason, "失效") {
		t.Fatalf("失效链接未被识别: %+v", got)
	}
}
