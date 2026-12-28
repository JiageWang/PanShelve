package drives

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// 业务接口遇到 AccessToken is invalid. AccessTokenExpired 时自动续签并重试，
// 同时通过回调把轮换后的新凭据安全回写，避免用户看到过期提示。
func TestAliyunCallAutoRefreshesOnExpiredToken(t *testing.T) {
	oldAPI, oldTokenAPI := aliyunAPI, aliyunTokenAPI
	oldHook := aliyunPersistHook
	defer func() {
		aliyunAPI, aliyunTokenAPI, aliyunPersistHook = oldAPI, oldTokenAPI, oldHook
		resetAliyunRefreshDedupe()
	}()
	resetAliyunRefreshDedupe()

	refreshes, lists := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token/refresh":
			refreshes++
			w.Write([]byte(`{"access_token":"fresh-at","refresh_token":"fresh-rt","drive_id":"d1"}`))
		case "/adrive/v3/file/list":
			lists++
			if r.Header.Get("Authorization") != "Bearer fresh-at" {
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(`{"code":"AccessTokenExpired","message":"AccessToken is invalid. AccessTokenExpired"}`))
				return
			}
			w.Write([]byte(`{"items":[{"file_id":"f1","name":"movie.mkv","type":"file","size":1024}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	aliyunAPI, aliyunTokenAPI = srv.URL, srv.URL

	var persisted []Credentials
	aliyunPersistHook = func(_, next Credentials) { persisted = append(persisted, next) }

	adapter := &aliyunAdapter{}
	res, err := adapter.ListFiles("root", Credentials{
		"accessToken": "old-at", "refreshToken": "old-rt", "driveId": "d1",
	})
	if err != nil {
		t.Fatalf("业务接口应无感续签并成功: %v", err)
	}
	if len(res) != 1 || res[0].ID != "f1" || refreshes != 1 || lists != 2 {
		t.Fatalf("续签重试异常: files=%+v refreshes=%d lists=%d", res, refreshes, lists)
	}
	if len(persisted) != 1 || persisted[0]["accessToken"] != "fresh-at" || persisted[0]["refreshToken"] != "fresh-rt" {
		t.Fatalf("新凭据未触发持久化回调: %+v", persisted)
	}
}

// HTTP 401 返回纯文本（非 JSON）时也应识别为 token 过期并自动续签，而非标记网络异常。
func TestAliyunCheckAuthHandlesPlain401(t *testing.T) {
	oldAPI, oldTokenAPI := aliyunAPI, aliyunTokenAPI
	defer func() {
		aliyunAPI, aliyunTokenAPI = oldAPI, oldTokenAPI
		resetAliyunRefreshDedupe()
	}()
	resetAliyunRefreshDedupe()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token/refresh":
			w.Write([]byte(`{"access_token":"new-at","refresh_token":"new-rt","user_id":"u1"}`))
		case "/v2/user/get":
			if r.Header.Get("Authorization") != "Bearer new-at" {
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte("AccessToken is invalid. AccessTokenExpired"))
				return
			}
			w.Write([]byte(`{"user_id":"u1","nick_name":"aliyun-user"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	aliyunAPI, aliyunTokenAPI = srv.URL, srv.URL

	adapter := &aliyunAdapter{}
	res, err := adapter.CheckAuth(Credentials{"accessToken": "old-at", "refreshToken": "old-rt"})
	if err != nil || !res.Valid || res.NetworkError || res.Refreshed == nil || res.Refreshed["accessToken"] != "new-at" {
		t.Fatalf("401 纯文本响应应触发续签并判定有效: %+v err=%v", res, err)
	}
	if !strings.Contains(res.Message, "登录有效") {
		t.Fatalf("提示语异常: %s", res.Message)
	}
}

// 保活与业务请求同时刷新同一轮换 refresh_token 时，只轮换一次，避免互相失效。
func TestAliyunRefreshAuthDeduplicatesConcurrentCalls(t *testing.T) {
	oldAPI, oldTokenAPI := aliyunAPI, aliyunTokenAPI
	defer func() {
		aliyunAPI, aliyunTokenAPI = oldAPI, oldTokenAPI
		resetAliyunRefreshDedupe()
	}()
	resetAliyunRefreshDedupe()

	var mu sync.Mutex
	refreshes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token/refresh" {
			mu.Lock()
			refreshes++
			mu.Unlock()
			w.Write([]byte(`{"access_token":"at-2","refresh_token":"rt-2"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	aliyunAPI, aliyunTokenAPI = srv.URL, srv.URL

	adapter := &aliyunAdapter{}
	creds := Credentials{"accessToken": "at-1", "refreshToken": "rt-1"}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := adapter.RefreshAuth(creds)
			if err != nil || out["accessToken"] != "at-2" || out["refreshToken"] != "rt-2" {
				t.Errorf("并发续签结果异常: %+v err=%v", out, err)
			}
		}()
	}
	wg.Wait()
	if refreshes != 1 {
		t.Fatalf("并发续签应只轮换一次，实际 %d 次", refreshes)
	}
}

// 老域名换票不可用时自动回退到新版 alipan 域名。
func TestAliyunRefreshAuthFallsBackToAlipanDomain(t *testing.T) {
	oldAPI, oldTokenAPI, oldFallback := aliyunAPI, aliyunTokenAPI, aliyunTokenAPIFallback
	defer func() {
		aliyunAPI, aliyunTokenAPI, aliyunTokenAPIFallback = oldAPI, oldTokenAPI, oldFallback
		resetAliyunRefreshDedupe()
	}()
	resetAliyunRefreshDedupe()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"code":"NotFound"}`))
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token/refresh" {
			w.Write([]byte(`{"access_token":"fallback-at","refresh_token":"fallback-rt"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer fallback.Close()

	// 主换票域名指向不可用的桩服务，回退域名指向可用的新版 alipan 桩。
	aliyunAPI, aliyunTokenAPI, aliyunTokenAPIFallback = primary.URL, primary.URL, fallback.URL
	adapter := &aliyunAdapter{}
	out, err := adapter.RefreshAuth(Credentials{"accessToken": "old-at", "refreshToken": "old-rt"})
	if err != nil || out["accessToken"] != "fallback-at" || out["refreshToken"] != "fallback-rt" {
		t.Fatalf("应回退到 alipan 域名换票: %+v err=%v", out, err)
	}
}
