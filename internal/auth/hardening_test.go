package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func setupAuthHardening(t *testing.T) {
	t.Helper()
	oldData, oldSecret, oldPass, oldGen := config.C.DataDir, config.C.JWTSecret, config.C.InitAdminPass, config.C.GeneratedAdminPass
	config.C.DataDir = t.TempDir()
	config.C.JWTSecret = "test-secret-at-least-32-characters-long"
	config.C.InitAdminPass = "RandomInitPass!2026"
	config.C.GeneratedAdminPass = true
	config.C.AdminPassHint = ""
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.DB.Close()
		db.DB = nil
		config.C.DataDir, config.C.JWTSecret = oldData, oldSecret
		config.C.InitAdminPass, config.C.GeneratedAdminPass = oldPass, oldGen
		invalidateTokenVersion(1)
	})
	if err := InitAdmin(); err != nil {
		t.Fatal(err)
	}
}

func TestMustChangePasswordBlocksOtherAPIs(t *testing.T) {
	setupAuthHardening(t)
	token, user, err := Login(config.C.InitAdminUser, config.C.InitAdminPass)
	if err != nil {
		t.Fatal(err)
	}
	if !user.MustChangePassword {
		t.Fatal("随机初始密码登录必须标记 mustChangePassword")
	}
	guard := Middleware(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	check := func(path, tok string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(&http.Cookie{Name: "panshelve_token", Value: tok})
		w := httptest.NewRecorder()
		guard(w, r)
		return w.Code
	}
	if code := check("/api/settings", token); code != http.StatusForbidden {
		t.Fatalf("未改密前应拦截其他接口: %d", code)
	}
	if code := check("/api/auth/password", token); code != http.StatusOK {
		t.Fatalf("改密接口应放行: %d", code)
	}
	claims, _ := core.VerifyJWT(token)
	if !claims.MustChange {
		t.Fatal("JWT 应携带 MustChange 声明")
	}
	if err := ChangePassword(claims.UID, config.C.InitAdminPass, "StrongNewPass!2026"); err != nil {
		t.Fatal(err)
	}
	newToken, user2, err := Login(config.C.InitAdminUser, "StrongNewPass!2026")
	if err != nil {
		t.Fatal(err)
	}
	if user2.MustChangePassword || check("/api/settings", newToken) != http.StatusOK {
		t.Fatal("改密后应解除限制")
	}
}

func TestLogoutRevokesJWT(t *testing.T) {
	setupAuthHardening(t)
	token, _, err := Login(config.C.InitAdminUser, config.C.InitAdminPass)
	if err != nil {
		t.Fatal(err)
	}
	guard := Middleware(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	check := func() int {
		r := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
		r.AddCookie(&http.Cookie{Name: "panshelve_token", Value: token})
		w := httptest.NewRecorder()
		guard(w, r)
		return w.Code
	}
	if check() != http.StatusForbidden {
		t.Fatal("前置条件：令牌应有效（受 MustChange 限制）")
	}
	r := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	r.AddCookie(&http.Cookie{Name: "panshelve_token", Value: token})
	RevokeFromRequest(r)
	invalidateTokenVersion(1)
	// 改密解除 MustChange 后验证原令牌已被登出吊销
	claims, _ := core.VerifyJWT(token)
	if err := ChangePassword(claims.UID, config.C.InitAdminPass, "StrongNewPass!2026"); err != nil {
		t.Fatal(err)
	}
	if check() != http.StatusUnauthorized {
		t.Fatal("登出后原令牌应立即失效")
	}
}
