package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestPasswordChangeRevokesOldJWT(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.DB.Close()
		config.C.DataDir = old
		invalidateTokenVersion(1)
	})
	core.InitCrypto()
	if err := InitAdmin(); err != nil {
		t.Fatal(err)
	}
	token, _, err := Login(config.C.InitAdminUser, config.C.InitAdminPass)
	if err != nil {
		t.Fatal(err)
	}
	guard := Middleware(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	// 直接构造带 Cookie 的请求校验鉴权中间件
	check := func(tok string) int {
		r := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
		r.AddCookie(&http.Cookie{Name: "panshelve_token", Value: tok})
		w := httptest.NewRecorder()
		guard(w, r)
		return w.Code
	}
	if code := check(token); code != http.StatusOK {
		t.Fatalf("修改密码前旧 token 应有效: %d", code)
	}
	claims, err := core.VerifyJWT(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := ChangePassword(claims.UID, config.C.InitAdminPass, "new-password-123"); err != nil {
		t.Fatal(err)
	}
	if code := check(token); code != http.StatusUnauthorized {
		t.Fatalf("修改密码后旧 token 应被吊销: %d", code)
	}
	if _, _, err := Login(config.C.InitAdminUser, "new-password-123"); err != nil {
		t.Fatalf("新密码应能登录: %v", err)
	}
}
