package drives

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseSetCookiesForDomainBaidu(t *testing.T) {
	setCookies := []string{
		"BDUSS=bduss-value; expires=Sat, 25-Dec-2027 00:00:00 GMT; path=/; domain=.baidu.com; httponly",
		"STOKEN=stoken-value; path=/; domain=.baidu.com",
		"PTOKEN=ptoken-value; path=/; domain=.baidu.com",
		"BAIDUID=ABC123:FG=1; path=/; domain=baidu.com",
		"PASSID=expired; expires=Thu, 25-Dec-2025 00:00:00 GMT; path=/; domain=passport.baidu.com",
		"__pus=quark-only; path=/; domain=.quark.cn",
	}
	// 夸克默认解析器必须继续只保留 quark.cn
	quarkOnly := ParseSetCookies(setCookies)
	if len(quarkOnly) != 1 || quarkOnly["__pus"] != "quark-only" {
		t.Fatalf("夸克默认 Cookie 过滤被破坏: %+v", quarkOnly)
	}
	// 百度扫码换票必须保留 .baidu.com 下的完整登录 Cookie
	baiduJar := ParseSetCookiesForDomain(setCookies, "baidu.com")
	for k, want := range map[string]string{
		"BDUSS": "bduss-value", "STOKEN": "stoken-value",
		"PTOKEN": "ptoken-value", "BAIDUID": "ABC123:FG=1",
	} {
		if baiduJar[k] != want {
			t.Fatalf("百度 Cookie %s 丢失或被过滤: got %q, want %q, all=%+v", k, baiduJar[k], want, baiduJar)
		}
	}
	if _, ok := baiduJar["PASSID"]; ok {
		t.Fatalf("已过期 Cookie 不应保留: %+v", baiduJar)
	}
	if _, ok := baiduJar["__pus"]; ok {
		t.Fatalf("非百度域 Cookie 不应保留: %+v", baiduJar)
	}
}

func TestBaiduDiskLocals(t *testing.T) {
	ok, bd := BaiduDiskLocals([]byte(`<script>window.locals = {"csrf":"xyz","isLogin":1,"uk":123,"userInfo":{"bdstoken":"a1b2c3d4e5f60718293a4b5c6d7e8f90"}};</script>`))
	if !ok || bd != "a1b2c3d4e5f60718293a4b5c6d7e8f90" {
		t.Fatalf("登录态解析失败: ok=%v bd=%q", ok, bd)
	}
	ok, bd = BaiduDiskLocals([]byte(`window.locals = {"isLogin":0,"uk":0,"userInfo":{"bdstoken":""}}`))
	if ok || bd != "" {
		t.Fatalf("未登录页面被误判为有效: ok=%v bd=%q", ok, bd)
	}
}

func TestBaiduCheckAuthRecoversMissingBdstoken(t *testing.T) {
	const token = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	old := baiduAPI
	defer func() { baiduAPI = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/disk/main"):
			if !strings.Contains(r.Header.Get("Cookie"), "BDUSS=valid") {
				w.Write([]byte(`window.locals = {"isLogin":0,"userInfo":{"bdstoken":""}}`))
				return
			}
			w.Write([]byte(`window.locals = {"isLogin":1,"userInfo":{"bdstoken":"` + token + `"}}`))
		case strings.HasPrefix(r.URL.Path, "/api/quota"):
			if r.URL.Query().Get("bdstoken") == token {
				w.Write([]byte(`{"errno":0,"used":1,"total":2}`))
			} else {
				w.Write([]byte(`{"errmsg":"用户未登录","errno":-6}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	baiduAPI = srv.URL

	adapter := &baiduAdapter{}
	result, err := adapter.CheckAuth(Credentials{"cookie": "BDUSS=valid; BAIDUID=abc:FG=1"})
	if err != nil || !result.Valid || result.Refreshed == nil || result.Refreshed["bdstoken"] != token {
		t.Fatalf("缺少 bdstoken 时应从主页补齐并判定有效: %+v err=%v", result, err)
	}
	// 补齐后的凭据再次检测应直接通过 /api/quota
	result2, err := adapter.CheckAuth(result.Refreshed)
	if err != nil || !result2.Valid || result2.Message != "登录有效" {
		t.Fatalf("补齐 bdstoken 后检测失败: %+v err=%v", result2, err)
	}
}

func TestBaiduCheckAuthQuotaSyncDelay(t *testing.T) {
	const token = "99887766554433221100aabbccddeeff"
	old := baiduAPI
	defer func() { baiduAPI = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/disk/main"):
			w.Write([]byte(`window.locals = {"isLogin":1,"userInfo":{"bdstoken":"` + token + `"}}`))
		case strings.HasPrefix(r.URL.Path, "/api/quota"):
			w.Write([]byte(`{"errmsg":"用户未登录","errno":-6}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	baiduAPI = srv.URL

	adapter := &baiduAdapter{}
	result, err := adapter.CheckAuth(Credentials{"cookie": "BDUSS=valid", "bdstoken": "stale"})
	if err != nil || !result.Valid || result.Refreshed == nil || result.Refreshed["bdstoken"] != token {
		t.Fatalf("quota 同步延迟时应回退主页判定有效并刷新 bdstoken: %+v err=%v", result, err)
	}
}
