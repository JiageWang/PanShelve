package drives

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBaiduFollowWithCookiesCollectsRedirectCookies(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Cookie"))
		switch r.URL.Path {
		case "/auth":
			http.SetCookie(w, &http.Cookie{Name: "STOKEN", Value: "passport-stoken", Domain: "passport.baidu.com"})
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(http.StatusFound)
		case "/redirect":
			http.SetCookie(w, &http.Cookie{Name: "STOKEN", Value: "pan-stoken", Domain: "pan.baidu.com"})
			http.SetCookie(w, &http.Cookie{Name: "PANPSC", Value: "pan-psc", Domain: "pan.baidu.com"})
			http.SetCookie(w, &http.Cookie{Name: "BAIDUID", Value: "ABC:FG=1", Domain: "baidu.com"})
			w.Header().Set("Location", "/done")
			w.WriteHeader(http.StatusFound)
		case "/done":
			http.SetCookie(w, &http.Cookie{Name: "csrfToken", Value: "csrf-1"})
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	jar := BaiduCookieJar{}
	BaiduFollowWithCookies(srv.URL+"/auth", jar, srv.URL+"/")
	out := jar.Clean()
	if out["STOKEN"] != "pan-stoken" || out["PANPSC"] != "pan-psc" || out["csrfToken"] != "csrf-1" {
		t.Fatalf("302 跳转链 Cookie 丢失: %+v", out)
	}
	if out["BAIDUID"] != "ABC" {
		t.Fatalf("BAIDUID 尾缀未清理: %q", out["BAIDUID"])
	}
	if len(seen) < 3 || !strings.Contains(seen[1], "STOKEN=passport-stoken") ||
		!strings.Contains(seen[2], "STOKEN=pan-stoken") {
		t.Fatalf("后续跳转未携带已累积 Cookie: %+v", seen)
	}
}

func TestVerifyBaiduLoginFallbackToGetInfo(t *testing.T) {
	old := baiduAPI
	defer func() { baiduAPI = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/disk/main", "/disk/home":
			fmt.Fprint(w, `window.locals={"isLogin":0,"userInfo":{}}`)
		case "/api/user/getinfo":
			fmt.Fprint(w, `{"errno":0,"data":{"uk":123456}}`)
		case "/api/gettemplatevariable":
			fmt.Fprint(w, `{"errno":0,"data":{"bdstoken":"fresh-token"}}`)
		}
	}))
	defer srv.Close()
	baiduAPI = srv.URL

	ok, bd, why := VerifyBaiduLogin("BDUSS=formal; STOKEN=pan")
	if !ok || bd != "fresh-token" {
		t.Fatalf("getinfo 后备校验应通过并补齐 bdstoken: ok=%v bd=%q why=%q", ok, bd, why)
	}
}
