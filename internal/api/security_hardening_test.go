package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func setupAPISecurityDB(t *testing.T) {
	t.Helper()
	config.C.DataDir = t.TempDir()
	config.C.JWTSecret = strings.Repeat("k", 48)
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		core.FlushLogs()
		_ = db.DB.Close()
		db.DB = nil
	})
}

func TestErrResponseSanitizesSensitiveDetails(t *testing.T) {
	setupAPISecurityDB(t)
	rec := httptest.NewRecorder()
	errResponse(rec, errors.New("夸克接口返回 HTTP 500: inner error, https://pan.quark.cn/1/clouddrive/file/move"))
	if rec.Code != 400 || strings.Contains(rec.Body.String(), "quark.cn") || strings.Contains(rec.Body.String(), "inner error") {
		t.Fatalf("敏感错误未脱敏: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "系统日志") {
		t.Fatalf("应给出通用提示: %s", rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	errResponse(rec2, errors.New("账号不存在"))
	if rec2.Code != 404 || !strings.Contains(rec2.Body.String(), "账号不存在") {
		t.Fatalf("友好业务错误应保留: %d %s", rec2.Code, rec2.Body.String())
	}
}

func TestSaveSettingsMergesMissingFields(t *testing.T) {
	setupAPISecurityDB(t)
	before := db.GetSettings()
	before.TMDB.APIKey = "keep-me"
	if err := db.SaveSettings(before); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"proxy":{"enabled":true}}`))
	rec := httptest.NewRecorder()
	handleSaveSettings(rec, req)
	if rec.Code != 200 {
		t.Fatalf("保存失败: %d %s", rec.Code, rec.Body.String())
	}
	after := db.GetSettings()
	if after.TMDB.APIKey != "keep-me" || after.Naming.TV != before.Naming.TV || !after.Proxy.Enabled {
		t.Fatalf("部分 PUT 不应清空/忽略其他设置: before=%+v after=%+v", before, after)
	}
}

func TestProxyTestRejectsInvalidURL(t *testing.T) {
	setupAPISecurityDB(t)
	req := httptest.NewRequest(http.MethodPost, "/api/proxy/test", strings.NewReader(`{"url":"file:///etc/passwd"}`))
	rec := httptest.NewRecorder()
	handleProxyTest(rec, req)
	if rec.Code != 400 {
		t.Fatalf("应拒绝危险代理协议: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPosterEndpointsRequireAuth(t *testing.T) {
	setupAPISecurityDB(t)
	h := NewHandler(fstest.MapFS{})
	for _, path := range []string{"/api/tmdb/poster?url=x", "/api/medialib/poster?key=x"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("海报代理未鉴权: %s -> %d", path, rec.Code)
		}
	}
}
