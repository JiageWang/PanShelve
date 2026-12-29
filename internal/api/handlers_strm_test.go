package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/auth"
	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestStrmSyncEndpoints(t *testing.T) {
	old := config.C.DataDir
	config.Load()
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()
	if err := auth.InitAdmin(); err != nil {
		t.Fatal(err)
	}
	token, err := core.SignJWT(1, "admin", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	guard := auth.Middleware
	authed := func(r *http.Request) *http.Request {
		r.AddCookie(&http.Cookie{Name: "panshelve_token", Value: token})
		return r
	}

	rec := httptest.NewRecorder()
	guard(handleStrmSync)(rec, httptest.NewRequest(http.MethodPost, "/api/strm/sync", nil))
	if rec.Code != 401 {
		t.Fatalf("未登录同步应返回 401，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	guard(handleStrmSyncStatus)(rec, httptest.NewRequest(http.MethodGet, "/api/strm/sync/status", nil))
	if rec.Code != 401 {
		t.Fatalf("未登录查询状态应返回 401，实际 %d", rec.Code)
	}

	s := db.GetSettings()
	s.Strm.LocalMovieRoot, s.Strm.LocalTVRoot = "", ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	guard(handleStrmSync)(rec, authed(httptest.NewRequest(http.MethodPost, "/api/strm/sync", nil)))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "本地 strm 映射目录") {
		t.Fatalf("未配置导出目录同步应返回 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	s = db.GetSettings()
	s.Strm.LocalMovieRoot = t.TempDir()
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	guard(handleStrmSync)(rec, authed(httptest.NewRequest(http.MethodPost, "/api/strm/sync", nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"added"`) {
		t.Fatalf("同步接口返回异常: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	guard(handleStrmSyncStatus)(rec, authed(httptest.NewRequest(http.MethodGet, "/api/strm/sync/status", nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"localMovieRoot"`) ||
		!strings.Contains(rec.Body.String(), `"lastSyncAt"`) {
		t.Fatalf("同步状态接口返回异常: %d %s", rec.Code, rec.Body.String())
	}
}

func TestStrmPlayRequiresValidSignature(t *testing.T) {
	old := config.C.DataDir
	config.Load()
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	rec := httptest.NewRecorder()
	strmEnabled(handleStrmPlay)(rec, httptest.NewRequest(http.MethodGet, "/api/strm/play?a=1&f=f1&s=invalid", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无效签名播放应返回 403，实际 %d", rec.Code)
	}

	s := db.GetSettings()
	s.Strm.Enabled = false
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	strmEnabled(handleStrmPlay)(rec, httptest.NewRequest(http.MethodGet, "/api/strm/play?a=1&f=f1&s=any", nil))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "关闭") {
		t.Fatalf("关闭 strm 后播放接口应停止，实际 %d %s", rec.Code, rec.Body.String())
	}
}
