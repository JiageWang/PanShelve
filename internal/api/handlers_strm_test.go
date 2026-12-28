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
	"panshelve/internal/strm"
)

func TestStrmServiceSwitch(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	// 无令牌不得读取服务地址与清单
	for _, path := range []string{"/api/strm/service", "/api/strm/playlist.m3u"} {
		rec := httptest.NewRecorder()
		h := strmAccess(handleStrmService)
		if path == "/api/strm/playlist.m3u" {
			h = strmEnabled(strmAccess(handleStrmPlaylist))
		}
		h(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 401 {
			t.Fatalf("无令牌访问 %s 应返回 401，实际 %d", path, rec.Code)
		}
	}

	svc := httptest.NewRecorder()
	strmAccess(handleStrmService)(svc, httptest.NewRequest(http.MethodGet, "/api/strm/service?t="+strm.PlaylistToken(), nil))
	if svc.Code != 200 || !strings.Contains(svc.Body.String(), `"enabled":true`) {
		t.Fatalf("默认应启用 strm 服务: %d %s", svc.Code, svc.Body.String())
	}

	pl := httptest.NewRecorder()
	strmEnabled(strmAccess(handleStrmPlaylist))(pl, httptest.NewRequest(http.MethodGet, "/api/strm/playlist.m3u?t="+strm.PlaylistToken(), nil))
	if pl.Code != 200 || !strings.Contains(pl.Body.String(), "#EXTM3U") {
		t.Fatalf("持有令牌的播放列表地址应可访问: %d %s", pl.Code, pl.Body.String())
	}

	s := db.GetSettings()
	s.Strm.Enabled = false
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	svc2 := httptest.NewRecorder()
	strmAccess(handleStrmService)(svc2, httptest.NewRequest(http.MethodGet, "/api/strm/service?t="+strm.PlaylistToken(), nil))
	if !strings.Contains(svc2.Body.String(), `"enabled":false`) {
		t.Fatalf("服务接口应正确反映关闭状态: %s", svc2.Body.String())
	}
	for _, path := range []string{"/api/strm/playlist.m3u", "/api/strm/play?a=1&f=x"} {
		rec := httptest.NewRecorder()
		strmEnabled(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 403 {
			t.Fatalf("关闭开关后 %s 应返回 403，实际 %d", path, rec.Code)
		}
	}
}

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

	rec = httptest.NewRecorder()
	guard(handleStrmSync)(rec, authed(httptest.NewRequest(http.MethodPost, "/api/strm/sync", nil)))
	if rec.Code != 400 {
		t.Fatalf("未配置目录同步应返回 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	s := db.GetSettings()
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
