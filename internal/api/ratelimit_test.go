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

func TestLoginRateLimit(t *testing.T) {
	old := config.C.DataDir
	oldUser, oldPass := config.C.InitAdminUser, config.C.InitAdminPass
	config.C.DataDir = t.TempDir()
	config.C.TrustProxyHeaders = false
	if config.C.InitAdminUser == "" {
		config.C.InitAdminUser = "admin"
	}
	if config.C.InitAdminPass == "" {
		config.C.InitAdminPass = "admin123"
	}
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	if err := auth.InitAdmin(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.DB.Close()
		config.C.DataDir = old
		config.C.InitAdminUser, config.C.InitAdminPass = oldUser, oldPass
	}()

	ip := "192.0.2.99"
	delete(loginAttempts, ip)
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login",
			strings.NewReader(`{"username":"admin","password":"wrong"}`))
		req.RemoteAddr = ip + ":12345"
		rec := httptest.NewRecorder()
		handleLogin(rec, req)
		if rec.Code != 401 {
			t.Fatalf("第 %d 次错误密码应返回 401，实际 %d", i+1, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"wrong"}`))
	req.RemoteAddr = ip + ":12345"
	rec := httptest.NewRecorder()
	handleLogin(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("连续失败后应限流 429，实际 %d", rec.Code)
	}

	// 模拟锁定到期：成功登录应清除失败计数，且响应不再暴露 token 字段
	loginMu.Lock()
	delete(loginAttempts, ip)
	loginMu.Unlock()
	good := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"`+config.C.InitAdminPass+`"}`))
	good.RemoteAddr = ip + ":12345"
	goodRec := httptest.NewRecorder()
	handleLogin(goodRec, good)
	if goodRec.Code != 200 {
		t.Fatalf("成功登录应返回 200，实际 %d: %s", goodRec.Code, goodRec.Body.String())
	}
	if strings.Contains(goodRec.Body.String(), `"token"`) {
		t.Fatal("登录响应不应返回 JWT 明文")
	}
	if len(goodRec.Result().Cookies()) == 0 || !goodRec.Result().Cookies()[0].HttpOnly {
		t.Fatal("登录应签发 HttpOnly Cookie")
	}
}
