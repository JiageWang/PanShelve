package core

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestDoRequestNoRedirectDoesNotMutateGlobalClient 保证不跟随重定向时不会污染全局客户端，
// 否则百度扫码调用一次后所有请求都会停止跟随 3xx，且并发调用会触发数据竞争。
func TestDoRequestNoRedirectDoesNotMutateGlobalClient(t *testing.T) {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jump" {
			http.Redirect(w, r, "/done", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()

	if httpClient.CheckRedirect == nil {
		t.Fatal("全局客户端初始 CheckRedirect 不应为空")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := DoRequestNoRedirect(http.MethodGet, target.URL+"/jump", nil, nil, 3*time.Second)
			if err != nil || r.Status != http.StatusFound {
				t.Errorf("不跟随重定向失败: %v %+v", err, r)
			}
		}()
	}
	wg.Wait()
	if httpClient.CheckRedirect == nil {
		t.Fatal("全局客户端 CheckRedirect 被污染")
	}
	r, err := DoRequest(http.MethodGet, target.URL+"/jump", nil, nil, 3*time.Second)
	if err != nil || r.Status != 200 || r.Text() != "ok" {
		t.Fatalf("全局客户端应继续跟随 3xx: %v %+v", err, r)
	}
}
