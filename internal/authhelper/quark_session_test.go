package authhelper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/core"
	"panshelve/internal/drives"
)

func TestExchangeQuarkTicketCollectsFullLoginChain(t *testing.T) {
	var flushCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/account/info":
			// 模拟官网 302 跳转：__pus 在重定向响应中下发，普通自动跟随客户端会丢失它。
			w.Header().Add("Set-Cookie", "__pus=long-lived-pus; Domain=.quark.cn; Path=/; HttpOnly")
			http.Redirect(w, r, "/account/redirected", http.StatusFound)
		case "/account/redirected":
			w.Header().Add("Set-Cookie", "ctoken=csrf-token; Domain=.quark.cn; Path=/")
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/auth/pc/flush":
			flushCookie = r.Header.Get("Cookie")
			w.Header().Add("Set-Cookie", "__puus=short-lived-puus; Domain=.quark.cn; Path=/; HttpOnly")
			_, _ = w.Write([]byte(`{"code":0,"status":200}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	oldSteps := quarkLoginSteps
	quarkLoginSteps = []string{
		srv.URL + "/",
		srv.URL + "/",
		srv.URL + "/account/info?st={TICKET}&lw=scan",
		srv.URL + "/account/user_login_method_info",
		srv.URL + "/auth/pc/flush",
	}
	defer func() { quarkLoginSteps = oldSteps }()

	creds, err := exchangeQuarkTicket("ticket-123")
	if err != nil {
		t.Fatalf("完整换票链失败: %v", err)
	}
	parsed := core.ParseCookieHeader(creds.Cookie())
	if parsed["__pus"] != "long-lived-pus" || parsed["__puus"] != "short-lived-puus" || parsed["ctoken"] != "csrf-token" {
		t.Fatalf("登录态不完整: %s", creds.Cookie())
	}
	if !strings.Contains(flushCookie, "__pus=long-lived-pus") {
		t.Fatalf("换票最后一步未携带长效 __pus: %q", flushCookie)
	}
	normalized, err := NormalizeCredentials(drives.Quark, BrowserPayload{Cookie: creds.Cookie()})
	if err != nil || normalized.Cookie() == "" {
		t.Fatalf("规范化凭据失败: %v", err)
	}
}
