package drives

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/core"
)

func TestMergeSetCookiesRollingPuUS(t *testing.T) {
	old := "__pus=long-lived; __puus=old-signature; ctoken=abc"
	updates := []string{
		"__puus=new-signature; Domain=.quark.cn; Path=/; HttpOnly; Max-Age=3600",
		"__pus=; Domain=.quark.cn; Max-Age=0",      // 删除指令不得覆盖长效 __pus
		"other=1; Domain=evil.example.com; Path=/", // 非夸克域忽略
	}
	got, changed := MergeSetCookies(old, updates)
	if !changed {
		t.Fatal("滚动 Cookie 应检测到变化")
	}
	parsed := core.ParseCookieHeader(got)
	if parsed["__pus"] != "long-lived" || parsed["__puus"] != "new-signature" || parsed["ctoken"] != "abc" {
		t.Fatalf("Cookie 合并结果不正确: %s", got)
	}
	if _, ok := parsed["other"]; ok {
		t.Fatalf("不应合并非夸克域 Cookie: %s", got)
	}
	_, changed = MergeSetCookies(got, updates)
	if changed {
		t.Fatal("相同 Cookie 重复合并不应产生变更")
	}
}

func TestQuarkRenewByPUSWithoutPuUSInRequest(t *testing.T) {
	var seenCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookie = r.Header.Get("Cookie")
		w.Header().Add("Set-Cookie", "__puus=fresh-signature; Domain=.quark.cn; Path=/")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"status":200}`))
	}))
	defer srv.Close()

	oldCfg, oldFlush := quarkConfigEndpoint, quarkFlushEndpoint
	quarkConfigEndpoint, quarkFlushEndpoint = srv.URL+"/config", srv.URL+"/flush"
	defer func() { quarkConfigEndpoint, quarkFlushEndpoint = oldCfg, oldFlush }()

	creds := Credentials{"cookie": "__pus=long-lived; __puus=expired-signature"}
	out, err := quarkRenewByPUS(creds)
	if err != nil {
		t.Fatalf("续签失败: %v", err)
	}
	if strings.Contains(seenCookie, "__puus") || !strings.Contains(seenCookie, "__pus=long-lived") {
		t.Fatalf("续签请求必须省略短期 __puus 并携带长效 __pus: %q", seenCookie)
	}
	if got := core.ParseCookieHeader(out.Cookie())["__puus"]; got != "fresh-signature" {
		t.Fatalf("未获得新 __puus: %s", out.Cookie())
	}
	if out.Cookie() == creds.Cookie() {
		t.Fatal("续签后 Cookie 应发生变化")
	}
}

func TestQuarkRenewRequiresPUS(t *testing.T) {
	if _, err := quarkRenewByPUS(Credentials{"cookie": "__puus=only-short"}); err == nil {
		t.Fatal("缺少长效 __pus 时应拒绝续签并提示重新扫码")
	}
}

func TestQuarkCheckAuthAutoRenewsExpiredPuUS(t *testing.T) {
	var sortCalls, configCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			configCalls++
			w.Header().Add("Set-Cookie", "__puus=renewed-signature; Domain=.quark.cn; Path=/")
			_, _ = w.Write([]byte(`{"code":0,"status":200}`))
			return
		}
		sortCalls++
		if strings.Contains(r.Header.Get("Cookie"), "__puus=renewed-signature") {
			_, _ = w.Write([]byte(`{"code":0,"data":{"list":[]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":31001,"message":"未登录"}`))
	}))
	defer srv.Close()

	oldAPI, oldCfg, oldFlush := quarkAPI, quarkConfigEndpoint, quarkFlushEndpoint
	quarkAPI = srv.URL
	quarkConfigEndpoint, quarkFlushEndpoint = srv.URL+"/config", srv.URL+"/flush"
	defer func() { quarkAPI, quarkConfigEndpoint, quarkFlushEndpoint = oldAPI, oldCfg, oldFlush }()

	a := &quarkAdapter{}
	res, err := a.CheckAuth(Credentials{"cookie": "__pus=long-lived; __puus=expired"})
	if err != nil {
		t.Fatalf("CheckAuth 异常: %v", err)
	}
	if !res.Valid || res.Refreshed == nil {
		t.Fatalf("应自动续签并返回有效结果: %+v", res)
	}
	if got := core.ParseCookieHeader(res.Refreshed.Cookie())["__puus"]; got != "renewed-signature" {
		t.Fatalf("未回传新签名: %s", res.Refreshed.Cookie())
	}
	if sortCalls != 2 || configCalls != 1 {
		t.Fatalf("调用次数不符: sort=%d config=%d", sortCalls, configCalls)
	}
}

func TestQuarkCallRetriesOnceAfterAuthExpired(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			w.Header().Add("Set-Cookie", "__puus=renewed; Domain=.quark.cn; Path=/")
			_, _ = w.Write([]byte(`{"code":0,"status":200}`))
			return
		}
		calls++
		if strings.Contains(r.Header.Get("Cookie"), "__puus=renewed") {
			_, _ = w.Write([]byte(`{"code":0,"data":{"ok":true}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":31002,"message":"登录失效"}`))
	}))
	defer srv.Close()

	oldAPI, oldCfg, oldFlush := quarkAPI, quarkConfigEndpoint, quarkFlushEndpoint
	quarkAPI = srv.URL
	quarkConfigEndpoint, quarkFlushEndpoint = srv.URL+"/config", srv.URL+"/flush"
	defer func() { quarkAPI, quarkConfigEndpoint, quarkFlushEndpoint = oldAPI, oldCfg, oldFlush }()

	a := &quarkAdapter{}
	data, err := a.call("GET", "/file/sort", nil, nil, Credentials{"cookie": "__pus=long-lived; __puus=expired"}, "", 0)
	if err != nil {
		t.Fatalf("续签后重试失败: %v", err)
	}
	if asBool(data["ok"]) != true || calls != 2 {
		t.Fatalf("预期续签后重试成功一次: data=%v calls=%d", data, calls)
	}
}

func TestAuthCheckResultJSONContractHidesCredentials(t *testing.T) {
	b, err := json.Marshal(AuthCheckResult{
		Valid: true, Message: "登录有效", Refreshed: Credentials{"cookie": "__pus=secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"valid":true`) || !strings.Contains(s, `"message":"登录有效"`) {
		t.Fatalf("检测结果的 JSON 字段应为小写 valid/message，便于前端解析: %s", s)
	}
	if strings.Contains(s, "Refreshed") || strings.Contains(s, "secret") {
		t.Fatalf("检测结果不得暴露凭据: %s", s)
	}
}

func TestQuarkCheckAuthRejectsAmbiguousResponses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"缺少业务 code", 200, `{"status":200}`},
		{"HTTP 错误但 code 为 0", 500, `{"code":0}`},
		{"code 为字符串成功但 HTTP 401", 401, `{"code":0,"message":"未登录"}`},
		{"业务成功但缺少真实文件列表", 200, `{"code":0,"data":{}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			oldAPI := quarkAPI
			quarkAPI = srv.URL
			defer func() { quarkAPI = oldAPI }()

			res, err := (&quarkAdapter{}).checkAuthOnce(Credentials{"cookie": "__pus=p; __puus=u"})
			if err != nil {
				t.Fatalf("checkAuthOnce 异常: %v", err)
			}
			if res.Valid {
				t.Fatalf("含糊/错误响应不得判定为有效: %+v", res)
			}
		})
	}
}

// TestQuarkOfficialHTTPMethods 校验每个夸克接口使用官方 Web 端要求的 HTTP 方法与查询参数。
func TestQuarkOfficialHTTPMethods(t *testing.T) {
	type hit struct {
		method string
		path   string
		query  string
	}
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, hit{r.Method, r.URL.Path, r.URL.RawQuery})
		switch r.URL.Path {
		case "/share/sharepage/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"st"}}`))
		case "/share/sharepage/detail":
			_, _ = w.Write([]byte(`{"code":0,"data":{"list":[{"fid":"f1","file_name":"a.mkv"}]}}`))
		case "/file/sort":
			_, _ = w.Write([]byte(`{"code":0,"data":{"list":[{"fid":"f1","file_name":"a.mkv","size":10}]}}`))
		case "/file/download":
			_, _ = w.Write([]byte(`{"code":0,"data":[{"download_url":"https://dl.example/a","file_name":"a.mkv"}]}`))
		case "/task":
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"status":2}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"t1"}}`))
		}
	}))
	defer srv.Close()

	oldAPI := quarkAPI
	quarkAPI = srv.URL
	defer func() { quarkAPI = oldAPI }()

	a := &quarkAdapter{}
	creds := Credentials{"cookie": "__pus=p; __puus=u"}
	if _, err := a.ListFiles("0", creds); err != nil {
		t.Fatalf("ListFiles 失败: %v", err)
	}
	if _, err := a.GetShareInfo(&ShareParseResult{ShareCode: "abc", Passcode: "pw"}, creds); err != nil {
		t.Fatalf("GetShareInfo 失败: %v", err)
	}
	if _, err := a.SaveToDrive(&ShareInfo{ShareCode: "abc", Stoken: "st"}, []string{"f1"}, "0", creds); err != nil {
		t.Fatalf("SaveToDrive 失败: %v", err)
	}
	link, err := a.GetDownloadUrl("f1", creds, nil)
	if err != nil {
		t.Fatalf("GetDownloadUrl 失败: %v", err)
	}
	if link.URL != "https://dl.example/a" || link.Headers["Cookie"] != creds.Cookie() {
		t.Fatalf("下载直链或鉴权头不正确: %+v", link)
	}
	if res, err := a.checkAuthOnce(creds); err != nil || !res.Valid {
		t.Fatalf("checkAuthOnce 应真实读取根目录成功: res=%+v err=%v", res, err)
	}

	want := map[string]string{
		"/file/sort":              "GET",
		"/share/sharepage/token":  "POST",
		"/share/sharepage/detail": "GET",
		"/share/sharepage/save":   "POST",
		"/task":                   "GET",
		"/file/download":          "POST",
	}
	seen := map[string]bool{}
	for _, h := range hits {
		wantMethod, ok := want[h.path]
		if !ok {
			continue
		}
		seen[h.path] = true
		if h.method != wantMethod {
			t.Fatalf("%s 应使用 %s，实际 %s", h.path, wantMethod, h.method)
		}
		if h.path == "/file/sort" && (!strings.Contains(h.query, "pdir_fid=0") ||
			!strings.Contains(h.query, "pr=ucpro") || !strings.Contains(h.query, "fr=pc")) {
			t.Fatalf("GET /file/sort 查询参数不完整: %q", h.query)
		}
	}
	for path := range want {
		if !seen[path] {
			t.Fatalf("未调用接口 %s", path)
		}
	}
}

func TestQuarkCheckAuthUnescapesHTMLEntityInError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte(`{"status":405,"error":"Method Not Allowed","message":"Request method &#39;POST&#39; not supported"}`))
	}))
	defer srv.Close()

	oldAPI := quarkAPI
	quarkAPI = srv.URL
	defer func() { quarkAPI = oldAPI }()

	res, err := (&quarkAdapter{}).checkAuthOnce(Credentials{"cookie": "__pus=p; __puus=u"})
	if err != nil {
		t.Fatalf("checkAuthOnce 异常: %v", err)
	}
	if res.Valid || strings.Contains(res.Message, "&#39;") {
		t.Fatalf("错误响应应判失败并解码 HTML 实体: %+v", res)
	}
}
